package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func TestFailedUpgradePreservesSQLActivation(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "sample")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const v1 = `{"name":"sample","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","store:docs","store:kv"],"store":{"schemaVersion":1,"collections":{"rows":{}}},"config":{"schema":{"type":"object","required":["title"],"properties":{"title":{"type":"string"}}}}}`
	const script = `skin.store.onInstall(function(){ skin.store.kv.set("schema","1") })`
	for name, data := range map[string]string{"plugin.json": v1, "index.js": script} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "sample", Version: "1.0.0", Manifest: []byte(v1), Config: []byte(`{"title":"original"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetOption(ctx, "plugin_enabled:sample", "1"); err != nil {
		t.Fatal(err)
	}
	q := jobs.New(db.DBX())
	start := func() *plugin.Manager {
		m := plugin.NewHost(plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}, Jobs: q})
		if err := m.Load(root); err != nil {
			m.Close()
			t.Fatal(err)
		}
		return m
	}
	check := func(m *plugin.Manager) {
		t.Helper()
		if list := m.List(); len(list) != 1 || !list[0].Enabled || list[0].Version != "1.0.0" {
			t.Fatalf("serving %+v", list)
		}
		view, err := m.PluginConfig("sample")
		if err != nil || view.Values["title"] != "original" {
			t.Fatalf("config %+v %v", view, err)
		}
		meta, err := db.GetPluginMeta(ctx, "sample")
		if err != nil || string(meta.Config) != `{"title":"original"}` || meta.Version != "1.0.0" {
			t.Fatalf("metadata %+v %v", meta, err)
		}
		if v, err := db.PluginMigrationLatest(ctx, "sample"); err != nil || v != 1 {
			t.Fatalf("migration %d %v", v, err)
		}
		if v, _, ok, err := db.GetPluginKV(ctx, "sample", "", "schema"); err != nil || !ok || v != "1" {
			t.Fatalf("KV %q %v", v, err)
		}
		if n, err := db.CountPluginDocs(ctx, "sample", "rows"); err != nil || n != 0 {
			t.Fatalf("docs %d %v", n, err)
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range map[string]string{
		"plugin.json": `{"name":"sample","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":["store:docs","store:kv","schedule:jobs"],"jobs":[{"name":"run"}],"store":{"schemaVersion":2,"collections":{"rows":{}}}}`,
		"index.js": `skin.jobs.register("run",function(){return {done:true}})
		skin.store.kv.set("schema","candidate")
		skin.store.collection("rows").put("entry",{v:2})
		skin.store.onUpgrade(function(){skin.store.kv.set("schema","2");skin.store.collection("rows").put("new",{v:2})})`,
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	m := start()
	defer func() { m.Close() }()
	check(m)
	if err := q.Create(ctx, jobs.Job{ID: "test", Plugin: "sample", Handler: "run", State: "paused", Payload: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ when, msg string }{
		{"host_jobs WHEN NEW.state='queued'", "queue refused"},
		{"plugin_meta WHEN NEW.version='2.0.0' AND (SELECT MAX(version) FROM plugin_migrations WHERE plugin='sample')=2", "metadata refused"},
	} {
		if _, err := db.DB().ExecContext(ctx, "CREATE TRIGGER reject_activation BEFORE UPDATE ON "+tc.when+" BEGIN SELECT RAISE(ABORT,'"+tc.msg+"'); END"); err != nil {
			t.Fatal(err)
		}
		if _, err := m.InstallBytes(ctx, buf.Bytes(), plugin.InstallOptions{AcceptUnverified: true, Consent: true}); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("expected %s, got %v", tc.msg, err)
		}
		check(m)
		if j, err := q.Get(ctx, "test"); err != nil || j.State != "paused" {
			t.Fatalf("queue %+v %v", j, err)
		}
		if _, err := db.DB().ExecContext(ctx, "DROP TRIGGER reject_activation"); err != nil {
			t.Fatal(err)
		}
		m.Close()
		m = start()
		check(m)
		if err := q.PausePlugin(ctx, "sample"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.InstallBytes(ctx, buf.Bytes(), plugin.InstallOptions{AcceptUnverified: true, Consent: true}); err != nil {
		t.Fatal(err)
	}
	if v, err := db.PluginMigrationLatest(ctx, "sample"); err != nil || v != 2 {
		t.Fatalf("upgrade %d %v", v, err)
	}
}
