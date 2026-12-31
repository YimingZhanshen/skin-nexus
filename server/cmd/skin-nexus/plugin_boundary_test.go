package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

type secretReadFault struct {
	pluginStore
	key string
}

func (s secretReadFault) GetPluginSecret(ctx context.Context, name, key string) ([]byte, []byte, int, bool, error) {
	if key == s.key {
		return nil, nil, 0, false, errors.New("secret read failed")
	}
	return s.pluginStore.GetPluginSecret(ctx, name, key)
}

func TestIndependentPartialLegacyLoad(t *testing.T) {
	for _, mode := range []string{"no box", "wrong key", "late decryption failure", "late read failure", "required", "plaintext only"} {
		t.Run(mode, func(t *testing.T) {
			ctx, db, root := t.Context(), pluginDatabase(t), t.TempDir()
			newBox := func() *plugin.SecretBox {
				box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
				if err != nil {
					t.Fatal(err)
				}
				return box
			}
			box := newBox()
			good := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}, SecretBox: box}
			bad := good
			required, nestedRequired := "", ""
			if mode == "required" {
				required = `"required":["token","group"],`
				nestedRequired = `"required":["key"],`
			}
			manifest := fmt.Sprintf(`{"name":"legacy","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object",%s"properties":{
				"label":{"type":"string"},"first":{"format":"secret"},"token":{"format":"secret"},"plain":{"format":"secret"},
				"group":{"type":"object",%s"properties":{"key":{"format":"secret"},"inner":{"type":"object","properties":{"extra":{"x-ui":"password"}}}}}
			}}}}`, required, nestedRequired)
			nested, deep, plain, token, first := rand.Text(), rand.Text(), rand.Text(), rand.Text(), rand.Text()
			script := fmt.Sprintf(`let v=skin.config.all(); if(v.group.key!==%q || v.group.inner.extra!==%q || v.plain!==%q || v.token!==%q || v.first!==%q) throw Error("incomplete secrets")`, nested, deep, plain, token, first)
			pluginFiles(t, root, "legacy", manifest, script)
			raw := fmt.Appendf(nil, `{"label":"original","group":{"key":%q,"inner":{"extra":%q}},"plain":%q}`, nested, deep, plain)
			if !strings.HasPrefix(mode, "late") {
				raw = fmt.Appendf(raw[:len(raw)-1], `,"first":%q}`, first)
			}
			if mode == "plaintext only" {
				raw = fmt.Appendf(raw[:len(raw)-1], `,"token":%q}`, token)
			}
			if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "legacy", Version: "1.0.0", Manifest: []byte(manifest), Config: raw}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetOption(ctx, "plugin_enabled:legacy", "1"); err != nil {
				t.Fatal(err)
			}
			initial := make(map[string]store.PluginSecret)
			put := func(key, value string, b *plugin.SecretBox) {
				ct, nonce, err := b.SealString(value)
				if err != nil {
					t.Fatal(err)
				}
				secret := store.PluginSecret{Ciphertext: ct, Nonce: nonce, KeyVersion: b.KeyVersion()}
				if err := db.SetPluginSecret(ctx, "legacy", key, secret); err != nil {
					t.Fatal(err)
				}
				initial[key] = secret
			}
			if mode != "plaintext only" {
				put("token", token, box)
			}
			switch mode {
			case "wrong key":
				bad.SecretBox = newBox()
			case "late decryption failure":
				bad.SecretBox = newBox()
				put("first", first, bad.SecretBox)
			case "late read failure":
				put("first", first, box)
				bad.Store = secretReadFault{pluginStore{st: db}, "token"}
			default:
				bad.SecretBox = nil
			}
			m := loadPluginHost(t, bad)
			if st := m.List()[0]; st.State != "error" || st.Enabled {
				t.Fatal("partial configuration activated")
			}
			for _, input := range []map[string]any{
				{"label": "changed"},
				{"label": "changed", "token": "********", "group": map[string]any{"key": "********"}},
				{"token": "", "group": map[string]any{"key": ""}},
				{"token": rand.Text(), "group": map[string]any{"key": rand.Text()}},
			} {
				if _, err := m.SavePluginConfig(ctx, "legacy", input); err == nil {
					t.Fatal("write accepted with unavailable secrets")
				}
			}
			upgrade := `{"name":"legacy","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":[]}`
			if _, err := m.InstallBytes(ctx, activationBundle(t, upgrade, "void 0"), plugin.InstallOptions{AcceptUnverified: true}); err == nil {
				t.Fatal("replacement discarded secrets")
			}
			if err := m.Disable(ctx, "legacy"); err != nil {
				t.Fatal(err)
			}
			m.Close()
			if got, err := db.GetPluginConfig(ctx, "legacy"); err != nil || !bytes.Equal(got, raw) {
				t.Fatal("legacy JSON changed", err)
			}
			count := func(want int) {
				t.Helper()
				var n int
				if err := db.DB().QueryRow("SELECT COUNT(*) FROM plugin_secrets WHERE plugin='legacy'").Scan(&n); err != nil || n != want {
					t.Fatal("unexpected ciphertext count", n, want, err)
				}
			}
			count(len(initial))
			for key, prev := range initial {
				got, err := db.GetPluginSecret(ctx, "legacy", key)
				if err != nil || !bytes.Equal(got.Ciphertext, prev.Ciphertext) || !bytes.Equal(got.Nonce, prev.Nonce) || got.KeyVersion != prev.KeyVersion {
					t.Fatal("ciphertext changed", key, err)
				}
			}
			// Repair the deliberately mixed keys and enable the startup probe.
			if mode == "late decryption failure" {
				put("first", first, box)
			}
			if err := db.SetOption(ctx, "plugin_enabled:legacy", "1"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				m = loadPluginHost(t, good)
				if st := m.List()[0]; !st.Enabled {
					t.Fatal("recovery failed", st.LastError)
				}
				view, err := m.PluginConfig("legacy")
				if err != nil {
					t.Fatal(err)
				}
				safe, err := json.Marshal(view.Values)
				if err != nil || bytes.Count(safe, []byte("********")) != 5 || view.Values["label"] != "original" {
					t.Fatal("incomplete masked configuration", err)
				}
				public, err := db.GetPluginConfig(ctx, "legacy")
				if err != nil {
					t.Fatal(err)
				}
				for _, value := range []string{nested, deep, plain, first, token} {
					if bytes.Contains(public, []byte(value)) || bytes.Contains(safe, []byte(value)) {
						t.Fatal("exposed secret")
					}
				}
				count(5)
				m.Close()
			}
		})
	}
}

const policyManifest = `{"name":"policy","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["auth:guards"]}`
const policyScript = `skin.guards.on("auth.join.check",()=>false,{onError:"deny"})
skin.guards.on("auth.login.check",()=>false,{onError:"deny"})
skin.guards.on("profile.update.check",()=>true,{onError:"allow"})`

func activePolicy(t *testing.T) (plugin.RuntimeConfig, *store.Mysql, *plugin.Manager) {
	t.Helper()
	db, root := pluginDatabase(t), t.TempDir()
	cfg := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}}
	m := loadPluginHost(t, cfg)
	if _, err := m.InstallBytes(t.Context(), activationBundle(t, policyManifest, policyScript), plugin.InstallOptions{AcceptUnverified: true, Consent: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(t.Context(), "policy"); err != nil {
		t.Fatal(err)
	}
	assertPolicy(t, m, "plugin.guard_denied")
	return cfg, db, m
}

func assertPolicy(t *testing.T, m *plugin.Manager, code string) {
	t.Helper()
	for _, kind := range []string{"auth.join.check", "auth.login.check", "profile.update.check", "user.registration.check"} {
		err := m.CheckGuard(t.Context(), kind, plugin.EventPayload{})
		if code == "" || kind == "profile.update.check" || kind == "user.registration.check" {
			if err != nil {
				t.Fatalf("%s should allow: %v", kind, err)
			}
			continue
		}
		var g *plugin.GuardError
		if !errors.As(err, &g) || g.Code != code || g.Plugin != "policy" {
			t.Fatalf("%s: want %s, got %v", kind, code, err)
		}
	}
}

func TestIndependentStagingFailure(t *testing.T) {
	for _, mode := range []string{"file", "bad lock"} {
		t.Run(mode, func(t *testing.T) {
			cfg, db, m := activePolicy(t)
			m.Close()
			pluginFiles(t, cfg.Dir, "peer", strings.Replace(policyManifest, "policy", "peer", 1), "void 0")
			if err := db.SetOption(t.Context(), "plugin_enabled:peer", "1"); err != nil {
				t.Fatal(err)
			}
			stage := filepath.Join(cfg.Dir, ".state", "staging")
			abandoned := filepath.Join(stage, "inspect-901.zip")
			if mode == "file" {
				if err := os.Remove(stage); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(stage, []byte("occupied"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				tree := filepath.Join(stage, "aa."+strings.Repeat("a", 32))
				for _, dir := range []string{tree, tree + ".lock"} {
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(abandoned, []byte("partial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(prev)
			m = loadPluginHost(t, cfg)
			if list := m.List(); len(list) != 2 || !list[0].Enabled || !list[1].Enabled {
				t.Fatal("discovery interrupted", list)
			}
			assertPolicy(t, m, "plugin.guard_denied")
			if !strings.Contains(logs.String(), "WARN") || !strings.Contains(logs.String(), "staging") {
				t.Fatal("missing staging warning")
			}
			if mode == "bad lock" {
				if _, err := os.Stat(abandoned); !os.IsNotExist(err) {
					t.Fatal("aborted remaining cleanup", err)
				}
			} else if _, err := m.InstallBytes(t.Context(), activationBundle(t, policyManifest, policyScript), plugin.InstallOptions{AcceptUnverified: true}); err == nil {
				t.Fatal("installed into invalid staging root")
			}
		})
	}
}

func TestIndependentMissingLiveTree(t *testing.T) {
	for _, mode := range []string{"live", "restart", "uninstall", "purge", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, db, m := activePolicy(t)
			if err := os.RemoveAll(filepath.Join(cfg.Dir, "policy")); err != nil {
				t.Fatal(err)
			}
			if mode != "live" {
				m.Close()
				m = loadPluginHost(t, cfg)
				assertPolicy(t, m, "plugin.guard_unavailable")
			}
			next := strings.Replace(policyManifest, "1.0.0", "2.0.0", 1)
			opts := plugin.InstallOptions{AcceptUnverified: true, Consent: true}
			for range 2 {
				if _, err := m.InstallBytes(ctx, activationBundle(t, next, `throw Error("rejected")`), opts); err == nil || !strings.Contains(err.Error(), "rejected") {
					t.Fatal("unexpected activation result", err)
				}
				if v, _, err := db.GetOption(ctx, "plugin_enabled:policy"); err != nil || v != "1" {
					t.Fatal("enabled option changed", v, err)
				}
				assertPolicy(t, m, "plugin.guard_unavailable")
				if list := m.List(); len(list) != 1 || list[0].State != "error" || list[0].Enabled {
					t.Fatal("missing error instance", list)
				}
			}
			m.Close()
			m = loadPluginHost(t, cfg)
			assertPolicy(t, m, "plugin.guard_unavailable")
			if err := m.SetGuardsBypassed(ctx, true); err != nil {
				t.Fatal(err)
			}
			assertPolicy(t, m, "")
			if err := m.SetGuardsBypassed(ctx, false); err != nil {
				t.Fatal(err)
			}
			assertPolicy(t, m, "plugin.guard_unavailable")
			switch mode {
			case "uninstall", "purge":
				if err := m.Uninstall(ctx, "policy", mode == "purge"); err != nil {
					t.Fatal(err)
				}
			case "replacement":
				if _, err := m.InstallBytes(ctx, activationBundle(t, next, "void 0"), opts); err != nil {
					t.Fatal(err)
				}
				if list := m.List(); len(list) != 1 || !list[0].Enabled {
					t.Fatal("new version not running")
				}
			default:
				if err := m.Disable(ctx, "policy"); err != nil {
					t.Fatal(err)
				}
			}
			assertPolicy(t, m, "")
			m.Close()
			assertPolicy(t, loadPluginHost(t, cfg), "")
		})
	}
}

func TestMissingLiveFailedRollback(t *testing.T) {
	ctx := t.Context()
	cfg := plugin.RuntimeConfig{Dir: t.TempDir(), Store: pluginStore{st: pluginDatabase(t)}}
	m := loadPluginHost(t, cfg)
	opts := plugin.InstallOptions{AcceptUnverified: true, Consent: true}
	for i, script := range []string{`throw Error("bad rollback")`, policyScript} {
		manifest := strings.Replace(policyManifest, "1.0.0", fmt.Sprintf("%d.0.0", i+1), 1)
		if _, err := m.InstallBytes(ctx, activationBundle(t, manifest, script), opts); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Enable(ctx, "policy"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(cfg.Dir, "policy")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.Rollback(ctx, "policy"); err == nil || !strings.Contains(err.Error(), "bad rollback") {
			t.Fatal("unexpected rollback result", err)
		}
		assertPolicy(t, m, "plugin.guard_unavailable")
		m.Close()
		m = loadPluginHost(t, cfg)
		assertPolicy(t, m, "plugin.guard_unavailable")
	}
}

func TestGuardDiscoveryDamage(t *testing.T) {
	for _, mode := range []string{"journals", "broken manifest", "legacy SQL", "legacy disk"} {
		t.Run(mode, func(t *testing.T) {
			cfg, db, m := activePolicy(t)
			m.Close()
			ctx := t.Context()
			write := func(path, body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			pluginFiles(t, cfg.Dir, "peer", strings.Replace(policyManifest, "policy", "peer", 1), "void 0")
			if err := db.SetOption(ctx, "plugin_enabled:peer", "1"); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "journals":
				for i := range 64 {
					write(filepath.Join(cfg.Dir, ".state", "pending", fmt.Sprintf("aa%d.json", i)), "{")
				}
				write(filepath.Join(cfg.Dir, ".state", "pending", "policy.json"), "{")
			case "broken manifest":
				write(filepath.Join(cfg.Dir, "policy", "plugin.json"), "{")
			default:
				raw := strings.Replace(policyManifest, "{", `{"routes":false,`, 1)
				if mode == "legacy SQL" {
					if err := os.RemoveAll(filepath.Join(cfg.Dir, "policy")); err != nil {
						t.Fatal(err)
					}
					if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "policy", Manifest: []byte(raw)}); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err := db.DB().Exec("DELETE FROM plugin_meta WHERE name='policy'"); err != nil {
						t.Fatal(err)
					}
					write(filepath.Join(cfg.Dir, "policy", "plugin.json"), raw)
				}
				write(filepath.Join(cfg.Dir, ".state", "rollback", "policy.json"), `{"Name":"policy","guardPolicies":{"auth.login.check":true}}`)
			}
			m = loadPluginHost(t, cfg)
			peer := false
			for _, st := range m.List() {
				if st.Name == "peer" && st.Enabled {
					peer = true
				}
			}
			if !peer {
				t.Fatal("healthy peer lost")
			}
			if strings.HasPrefix(mode, "legacy") {
				for _, kind := range []string{"auth.join.check", "auth.login.check", "profile.update.check", "user.registration.check"} {
					var g *plugin.GuardError
					if err := m.CheckGuard(ctx, kind, plugin.EventPayload{}); !errors.As(err, &g) || g.Code != "plugin.guard_unavailable" || g.Plugin != "policy" {
						t.Fatal(kind, err)
					}
				}
			} else {
				assertPolicy(t, m, "plugin.guard_unavailable")
			}
		})
	}
}
