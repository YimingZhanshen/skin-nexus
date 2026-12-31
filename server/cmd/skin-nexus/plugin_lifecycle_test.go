package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func pluginDatabase(t *testing.T) *store.Mysql {
	t.Helper()
	db, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	return db
}

func pluginFiles(t *testing.T, root, name, manifest, script string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for filename, body := range map[string]string{"plugin.json": manifest, "index.js": script} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func loadPluginHost(t *testing.T, cfg plugin.RuntimeConfig) *plugin.Manager {
	t.Helper()
	m := plugin.NewHost(cfg)
	t.Cleanup(func() { m.Close() })
	if err := m.Load(cfg.Dir); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPlainActivationLostCommitAcknowledgement(t *testing.T) {
	for _, op := range []string{"enable", "reload"} {
		for _, unavailable := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ledgerUnavailable=%t", op, unavailable), func(t *testing.T) {
				ctx := t.Context()
				db := pluginDatabase(t)
				root := t.TempDir()
				st := &lostCommitStore{pluginStore: pluginStore{st: db}, loseReply: true}
				q := jobs.New(db.DBX())
				cfg := plugin.RuntimeConfig{Dir: root, Store: st, Jobs: q}
				const manifest = `{"name":"sample","version":"%d.0.0","hookApi":2,"entrypoint":"index.js","permissions":["store:docs","store:kv","schedule:jobs","http:routes"],"store":{"schemaVersion":%d},"jobs":[{"name":"work"}],"routes":[{"method":"GET","path":"/read","tier":"public"}]}`
				const script = `skin.jobs.register("work",function(){return {done:true}})
skin.route("GET","/read",function(){return %d})`
				pluginFiles(t, root, "sample", fmt.Sprintf(manifest, 1, 1), fmt.Sprintf(script, 1))
				m := loadPluginHost(t, cfg)
				change := m.Enable
				if op == "reload" {
					if err := m.Enable(ctx, "sample"); err != nil {
						t.Fatal(err)
					}
					change = m.Reload
				}
				if err := q.Create(ctx, jobs.Job{ID: "paused", Plugin: "sample", Handler: "work", State: "paused", Payload: []byte("{}")}); err != nil {
					t.Fatal(err)
				}
				pluginFiles(t, root, "sample", fmt.Sprintf(manifest, 2, 2), fmt.Sprintf(script, 2)+`
skin.store.kv.set("entry","v2")
function migrate(){skin.store.kv.set("format","v2")}
skin.store.onInstall(migrate)
skin.store.onUpgrade(migrate)`)
				st.afterCommit = func() { st.unavailable = unavailable }
				err := change(ctx, "sample")
				if (err != nil) != unavailable || st.afterCommit != nil {
					t.Fatal("commit fault", err)
				}
				if v, err := db.PluginMigrationLatest(ctx, "sample"); err != nil || v != 2 {
					t.Fatal(v, err)
				}
				for _, key := range []string{"entry", "format"} {
					if v, _, ok, err := db.GetPluginKV(ctx, "sample", "", key); err != nil || !ok || v != "v2" {
						t.Fatal(key, err)
					}
				}
				if rec, err := db.GetPluginMeta(ctx, "sample"); err != nil || rec.Version != "2.0.0" || rec.State != "enabled" || rec.LastError != "" {
					t.Fatal("metadata regressed", rec, err)
				}
				if v, ok, err := db.GetOption(ctx, "plugin_enabled:sample"); err != nil || !ok || v != "1" {
					t.Fatal(v, err)
				}
				if j, err := q.Get(ctx, "paused"); err != nil || j.State != "queued" {
					t.Fatal(j.State, err)
				}
				check := func(blocked bool) {
					t.Helper()
					w := httptest.NewRecorder()
					m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/plugins/sample/read", nil))
					if blocked {
						if w.Code != 404 || m.List()[0].Enabled {
							t.Fatal("served uncertain generation")
						}
					} else if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "2" {
						t.Fatal("wrong generation", w.Code, w.Body)
					}
				}
				check(unavailable)
				m.Close()
				st.unavailable = false
				m = loadPluginHost(t, cfg)
				check(false)
			})
		}
	}
}

func TestNestedSecretsLifecycle(t *testing.T) {
	db := pluginDatabase(t)
	ctx := t.Context()
	root := t.TempDir()
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}, SecretBox: box}
	const manifest = `{"name":"sample","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","http:routes"],"routes":[{"method":"GET","path":"/check","tier":"public"}],"config":{"schema":{"type":"object","required":["credentials"],"properties":{
"credentials.token":{"type":"string","x-ui":"password"},
"credentials":{"type":"object","required":["token"],"properties":{"token":{"type":"string","format":"secret"},"label":{"type":"string"},"inner":{"type":"object","properties":{"extra":{"type":"string","x-ui":"password"}}}}}
}}}}`
	// The route checks that distinct fields survive without returning them.
	script := `skin.route("GET","/check",function(){let c=skin.config.all();return c.credentials.token.length===32 && c["credentials.token"].length===33 && c.credentials.inner.extra.length===34})`
	pluginFiles(t, root, "sample", manifest, script)
	m := loadPluginHost(t, cfg)
	secret, flat, extra := rand.Text()[:16]+rand.Text()[:16], rand.Text()[:16]+rand.Text()[:17], rand.Text()[:17]+rand.Text()[:17]
	values := func(v string) map[string]any {
		return map[string]any{"credentials.token": flat, "credentials": map[string]any{"token": v, "label": "first", "inner": map[string]any{"extra": extra}}}
	}
	for _, value := range []string{"", "********"} {
		if _, err := m.SavePluginConfig(ctx, "sample", values(value)); err == nil {
			t.Fatal("missing required secret accepted")
		}
	}
	view, err := m.SavePluginConfig(ctx, "sample", values(secret))
	if err != nil {
		t.Fatal(err)
	}
	safe := func(data []byte) {
		t.Helper()
		for _, v := range []string{secret, flat, extra} {
			if bytes.Contains(data, []byte(v)) {
				t.Fatal("secret disclosed")
			}
		}
	}
	assertView := func() {
		t.Helper()
		view, err := m.PluginConfig("sample")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		safe(raw)
		obj := view.Values["credentials"].(map[string]any)
		if obj["token"] != "********" || view.Values["credentials.token"] != "********" || obj["inner"].(map[string]any)["extra"] != "********" {
			t.Fatal("missing mask")
		}
		meta, err := db.GetPluginMeta(ctx, "sample")
		if err != nil {
			t.Fatal(err)
		}
		safe(meta.Config)
		if bytes.Contains(meta.Config, []byte("token")) || bytes.Contains(meta.Config, []byte("extra")) {
			t.Fatal("secret in public metadata")
		}
	}
	assertView()
	// A rejected ciphertext update must also roll back the public fields.
	if _, err := db.DB().ExecContext(ctx, `CREATE TRIGGER fail_secret BEFORE UPDATE ON plugin_secrets
		BEGIN SELECT RAISE(ABORT,'secret refused'); END`); err != nil {
		t.Fatal(err)
	}
	changed := values(rand.Text())
	changed["credentials"].(map[string]any)["label"] = "rejected"
	if _, err := m.SavePluginConfig(ctx, "sample", changed); err == nil || !strings.Contains(err.Error(), "secret refused") {
		t.Fatal("missing encryption storage error", err)
	}
	if meta, err := db.GetPluginMeta(ctx, "sample"); err != nil || !bytes.Contains(meta.Config, []byte("first")) {
		t.Fatal("partial configuration update", err)
	}
	// Leaving the trigger in place also proves a masked save does not
	// replace the stored ciphertext.
	if _, err := m.SavePluginConfig(ctx, "sample", view.Values); err != nil {
		t.Fatal(err)
	}
	delete(view.Values["credentials"].(map[string]any), "token")
	if _, err := m.SavePluginConfig(ctx, "sample", view.Values); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SavePluginConfig(ctx, "sample", values("")); err == nil {
		t.Fatal("cleared required field")
	}
	if _, err := db.DB().ExecContext(ctx, "DROP TRIGGER fail_secret"); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	restart := func() {
		t.Helper()
		m.Close()
		m = loadPluginHost(t, cfg)
		assertView()
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/plugins/sample/check", nil))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "true" {
			t.Fatal("VM did not recover all values", w.Code)
		}
	}
	restart()
	v2 := strings.Replace(strings.Replace(manifest, "1.0.0", "2.0.0", 1), `"label":{"type":"string"},`, "", 1)
	if _, err := m.InstallBytes(ctx, activationBundle(t, v2, script), plugin.InstallOptions{AcceptUnverified: true, Consent: true}); err != nil {
		t.Fatal(err)
	}
	receipt, err := os.ReadFile(filepath.Join(root, ".state", "rollback", "sample.json"))
	if err != nil || !bytes.Contains(receipt, []byte("first")) {
		t.Fatal("missing public snapshot", err)
	}
	safe(receipt)
	restart()
	if err := m.Rollback(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	restart()
	rows, err := db.DB().QueryContext(ctx, "SELECT ciphertext,nonce FROM plugin_secrets WHERE plugin='sample'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]bool{secret: true, flat: true, extra: true}
	for rows.Next() {
		var ct, nonce []byte
		if err := rows.Scan(&ct, &nonce); err != nil {
			t.Fatal(err)
		}
		safe(ct)
		v, err := box.OpenString(ct, nonce)
		if err != nil || !want[v] {
			t.Fatal("incorrect encrypted value", err)
		}
		delete(want, v)
	}
	if rows.Err() != nil || len(want) != 0 {
		t.Fatal("missing encrypted fields", rows.Err())
	}
}

func TestPluginPurgeRemovesRollbackAndLeases(t *testing.T) {
	db := pluginDatabase(t)
	ctx := t.Context()
	q := jobs.New(db.DBX())
	root := t.TempDir()
	cfg := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}, Jobs: q}
	m := loadPluginHost(t, cfg)
	const manifest = `{"name":"sample","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","schedule:jobs"],"jobs":[{"name":"work"}],"config":{"schema":{"type":"object","properties":{"title":{"type":"string","default":"fresh"}}}}}`
	install := func(version string) {
		t.Helper()
		if _, err := m.InstallBytes(ctx, activationBundle(t, strings.Replace(manifest, "1.0.0", version, 1), `skin.jobs.register("work",function(){return {done:true}})`), plugin.InstallOptions{AcceptUnverified: true, Consent: true}); err != nil {
			t.Fatal(err)
		}
	}
	install("1.0.0")
	if _, err := m.SavePluginConfig(ctx, "sample", map[string]any{"title": "previous"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	install("2.0.0")
	for _, id := range []string{"claimed", "queued", "paused", "done"} {
		state := id
		if id == "claimed" {
			state = "queued"
		}
		if err := q.Create(ctx, jobs.Job{ID: id, Plugin: "sample", Handler: "work", OwnerUID: 1, State: state, Payload: []byte("{}"), RunAfter: time.Now().Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := q.Claim(ctx, "old", time.Now(), 90*time.Second)
	if err != nil || j == nil {
		t.Fatal("missing claim", err)
	}
	backup := filepath.Join(root, ".state", "rollback", "sample")
	if _, err := os.Stat(backup); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(ctx, "sample", true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{backup, backup + ".json", filepath.Join(root, ".state", "pending", "sample"), filepath.Join(root, ".state", "origins", "sample.json")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("purge left state", err)
		}
	}
	if err := m.Rollback(ctx, "sample"); !errors.Is(err, plugin.ErrNoRollback) {
		t.Fatal("purge allowed rollback", err)
	}
	m.Close()
	m = loadPluginHost(t, cfg)
	install("1.0.0")
	if err := m.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if err := q.Requeue(ctx, j.ID, "old"); err != nil {
		t.Fatal(err)
	}
	if _, n, err := q.List(ctx, "sample", "", 1, 10); err != nil || n != 0 {
		t.Fatal("resurrected jobs", n, err)
	}
	if view, err := m.PluginConfig("sample"); err != nil || view.Values["title"] != "fresh" {
		t.Fatal("resurrected settings", err)
	}
}

func TestFailedLegacyActivationMaskedSave(t *testing.T) {
	for _, omit := range []bool{false, true} {
		t.Run(fmt.Sprintf("omit=%t", omit), func(t *testing.T) {
			ctx, db, root := t.Context(), pluginDatabase(t), t.TempDir()
			box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
			if err != nil {
				t.Fatal(err)
			}
			cfg := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}, SecretBox: box}
			const manifest = `{"name":"sample","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"},"group":{"type":"object","required":["key"],"properties":{"key":{"type":"string","format":"secret"}}}}}}}`
			pluginFiles(t, root, "sample", manifest, `throw new Error("startup failed")`)
			value := rand.Text()
			raw := fmt.Appendf(nil, `{"label":"old","group":{"key":%q}}`, value)
			if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "sample", Version: "1.0.0", HookAPI: 2, Runtime: "goja", Manifest: []byte(manifest), Config: raw, State: "loaded"}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetOption(ctx, "plugin_enabled:sample", "1"); err != nil {
				t.Fatal(err)
			}
			m := loadPluginHost(t, cfg)
			if !strings.Contains(m.List()[0].LastError, "startup failed") {
				t.Fatal(m.List()[0].LastError)
			}
			view, err := m.PluginConfig("sample")
			if err != nil || view.Values["group"].(map[string]any)["key"] != "********" {
				t.Fatal("legacy value not masked", err)
			}
			view.Values["label"] = "new"
			if omit {
				delete(view.Values, "group")
			}
			// Fail each half of the transaction in turn. The public update
			// must see the new ciphertext, but a rollback must undo it.
			for _, trigger := range []string{
				`BEFORE INSERT ON plugin_secrets`,
				`BEFORE UPDATE OF config ON plugin_meta WHEN EXISTS (SELECT 1 FROM plugin_secrets WHERE plugin='sample')`,
			} {
				if _, err := db.DB().Exec(`CREATE TRIGGER reject_import ` + trigger + ` BEGIN SELECT RAISE(ABORT,'import refused'); END`); err != nil {
					t.Fatal(err)
				}
				if _, err := m.SavePluginConfig(ctx, "sample", view.Values); err == nil || !strings.Contains(err.Error(), "import refused") {
					t.Fatal("missing import", trigger, err)
				}
				if meta, err := db.GetPluginMeta(ctx, "sample"); err != nil || !bytes.Equal(meta.Config, raw) {
					t.Fatal("failed transaction lost legacy config", err)
				}
				var rows int
				if err := db.DB().QueryRow("SELECT COUNT(*) FROM plugin_secrets WHERE plugin='sample'").Scan(&rows); err != nil || rows != 0 {
					t.Fatal("failed transaction published ciphertext", rows, err)
				}
				if _, err := db.DB().Exec("DROP TRIGGER reject_import"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.SavePluginConfig(ctx, "sample", view.Values); err != nil {
				t.Fatal(err)
			}
			if meta, err := db.GetPluginMeta(ctx, "sample"); err != nil || bytes.Contains(meta.Config, []byte(value)) {
				t.Fatal("plaintext persisted", err)
			}
			var ct, nonce []byte
			if err := db.DB().QueryRow("SELECT ciphertext,nonce FROM plugin_secrets WHERE plugin='sample'").Scan(&ct, &nonce); err != nil {
				t.Fatal(err)
			}
			if got, err := box.OpenString(ct, nonce); err != nil || got != value {
				t.Fatal("ciphertext mismatch", err)
			}
			m.Close()
			pluginFiles(t, root, "sample", manifest, fmt.Sprintf(`if(skin.config.get("group").key!==%q || skin.config.get("label")!=="new") throw Error("lost configuration")`, value))
			if st := loadPluginHost(t, cfg).List()[0]; !st.Enabled {
				t.Fatal("restart failed", st.LastError)
			}
		})
	}
}
