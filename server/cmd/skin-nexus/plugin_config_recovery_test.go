package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

const repairManifest = `{"name":"repair","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"},"token":{"format":"secret"},"group":{"type":"object","properties":{"key":{"x-ui":"password"}}}}}}}`
const withoutConfig = `{"name":"repair","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":[]}`

func repairHostConfig(t *testing.T) (plugin.RuntimeConfig, *store.Mysql) {
	t.Helper()
	db := pluginDatabase(t)
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	return plugin.RuntimeConfig{Dir: t.TempDir(), Store: pluginStore{st: db}, SecretBox: box}, db
}

func installRepair(t *testing.T, m *plugin.Manager, manifest string) error {
	t.Helper()
	_, err := m.InstallBytes(t.Context(), activationBundle(t, manifest, "void 0"), plugin.InstallOptions{AcceptUnverified: true, Consent: true})
	return err
}

func TestReviewMissingSQLManifest(t *testing.T) {
	for _, source := range []string{"sql", "live", "rollback", "pending", "unknown", "unmatched version", "live with box"} {
		t.Run(source, func(t *testing.T) {
			ctx := t.Context()
			cfg, db := repairHostConfig(t)
			secret := rand.Text()
			raw := fmt.Appendf(nil, `{"group":{"key":%q}}`, secret)
			meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Config: raw}
			if source == "sql" {
				meta.Manifest = []byte(repairManifest)
			}
			if err := db.UpsertPluginMeta(ctx, meta); err != nil {
				t.Fatal(err)
			}
			root := cfg.Dir
			dir := "repair"
			switch source {
			case "rollback":
				root = filepath.Join(cfg.Dir, ".state", "rollback")
			case "pending":
				root = filepath.Join(cfg.Dir, ".state", "pending", "repair")
				dir = "tree"
			}
			if source != "unknown" {
				manifest := repairManifest
				if source == "unmatched version" {
					manifest = strings.Replace(manifest, "1.0.0", "0.5.0", 1)
				}
				pluginFiles(t, root, dir, manifest, "void 0")
				if err := os.Remove(filepath.Join(root, dir, "index.js")); err != nil {
					t.Fatal(err)
				}
			}
			if source != "live with box" {
				cfg.SecretBox = nil
			}
			m := loadPluginHost(t, cfg)
			err := installRepair(t, m, withoutConfig)
			got, readErr := db.GetPluginConfig(ctx, "repair")
			if readErr != nil {
				t.Fatal(readErr)
			}
			var count int
			if e := db.DB().QueryRow("SELECT COUNT(*) FROM plugin_secrets WHERE plugin='repair'").Scan(&count); e != nil {
				t.Fatal(e)
			}
			if cfg.SecretBox != nil {
				if err != nil || count != 1 || bytes.Contains(got, []byte(secret)) {
					t.Fatal("expected lossless encrypted repair", count, err)
				}
				var ct, nonce []byte
				if e := db.DB().QueryRow("SELECT ciphertext,nonce FROM plugin_secrets WHERE plugin='repair'").Scan(&ct, &nonce); e != nil {
					t.Fatal(e)
				}
				if value, e := cfg.SecretBox.OpenString(ct, nonce); e != nil || value != secret {
					t.Fatal("wrong migrated value", e)
				}
				return
			}
			if err == nil || !bytes.Equal(raw, got) || count != 0 {
				t.Fatal("legacy JSON was overwritten", count, err)
			}
			if source != "unknown" && source != "unmatched version" && !errors.Is(err, plugin.ErrPluginNoSecrets) {
				t.Fatal("missed historical declaration", err)
			}
		})
	}
}

type configAckFault struct {
	*lostCommitStore
	blockRead bool
}

func (s *configAckFault) GetPluginSecret(ctx context.Context, name, key string) ([]byte, []byte, int, bool, error) {
	if s.blockRead {
		return nil, nil, 0, false, errors.New("reconciliation offline")
	}
	return s.pluginStore.GetPluginSecret(ctx, name, key)
}

func TestReviewSaveAck(t *testing.T) {
	for _, mode := range []string{"rotate", "delete", "rotate while offline", "delete while offline"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, db := repairHostConfig(t)
			st := &configAckFault{lostCommitStore: &lostCommitStore{pluginStore: pluginStore{st: db}, loseReply: true}}
			cfg.Store = st
			pluginFiles(t, cfg.Dir, "repair", repairManifest, `throw Error("failed startup")`)
			original, updated := rand.Text(), rand.Text()
			if strings.HasPrefix(mode, "delete") {
				updated = ""
			}
			meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(repairManifest), Config: fmt.Appendf(nil, `{"token":%q,"label":"old"}`, original)}
			if err := db.UpsertPluginMeta(ctx, meta); err != nil {
				t.Fatal(err)
			}
			if err := db.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
				t.Fatal(err)
			}
			m := loadPluginHost(t, cfg)
			if !strings.Contains(m.List()[0].LastError, "failed startup") {
				t.Fatal(m.List())
			}
			st.afterCommit = func() { st.blockRead = strings.Contains(mode, "offline") }
			if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "first", "token": updated}); err == nil || !strings.Contains(err.Error(), "lost commit acknowledgement") {
				t.Fatal(err)
			}
			check := func(label string) {
				t.Helper()
				v, err := db.GetPluginConfig(ctx, "repair")
				if err != nil || bytes.Contains(v, []byte(original)) || !bytes.Contains(v, []byte(label)) {
					t.Fatal("incorrect public configuration", err)
				}
				s, err := db.GetPluginSecret(ctx, "repair", "token")
				if updated == "" {
					if !errors.Is(err, store.ErrNotFound) {
						t.Fatal("deleted secret restored", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got, err := cfg.SecretBox.OpenString(s.Ciphertext, s.Nonce); err != nil || got != updated {
					t.Fatal("rotation undone", err)
				}
			}
			check("first")
			if st.blockRead {
				if _, err := m.PluginConfig("repair"); err == nil {
					t.Fatal("trusted stale snapshot")
				}
				if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "unsafe"}); err == nil {
					t.Fatal("accepted save without reconciliation")
				}
				check("first")
				st.blockRead = false
			}
			view, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "second"})
			if err != nil || (view.Values["token"] == "********") != (updated != "") {
				t.Fatal("invalid refreshed form", err)
			}
			check("second")
			if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "third", "token": "********"}); err != nil {
				t.Fatal(err)
			}
			check("third")
		})
	}
}

func TestGuardConfigAfterUnconfirmedSave(t *testing.T) {
	ctx := t.Context()
	cfg, db := repairHostConfig(t)
	st := &configAckFault{lostCommitStore: &lostCommitStore{pluginStore: pluginStore{st: db}, loseReply: true}}
	cfg.Store = st
	manifest := strings.Replace(repairManifest, `["config"]`, `["config","auth:guards"]`, 1)
	pluginFiles(t, cfg.Dir, "repair", manifest, `
		skin.guards.on("auth.join.check",()=>!skin.config.get("token"),{onError:"deny"})
		skin.guards.on("auth.login.check",()=>!skin.config.all().token,{onError:"deny"})`)
	m := loadPluginHost(t, cfg)
	if err := m.Enable(ctx, "repair"); err != nil {
		t.Fatal(err)
	}
	st.afterCommit = func() { st.blockRead = true }
	if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"token": rand.Text()}); err == nil || !strings.Contains(err.Error(), "reconciliation offline") {
		t.Fatal(err)
	}
	check := func(code string) {
		t.Helper()
		for _, kind := range []string{"auth.join.check", "auth.login.check"} {
			var g *plugin.GuardError
			if err := m.CheckGuard(ctx, kind, plugin.EventPayload{}); !errors.As(err, &g) || g.Code != code {
				t.Fatal(kind, code, err)
			}
		}
	}
	check("plugin.guard_unavailable")
	st.blockRead = false
	if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "fresh"}); err != nil {
		t.Fatal(err)
	}
	check("plugin.guard_denied")
}

func TestReviewNoMetaSave(t *testing.T) {
	ctx := t.Context()
	cfg, db := repairHostConfig(t)
	pluginFiles(t, cfg.Dir, "repair", repairManifest, "void 0")
	if _, err := db.DB().Exec(`CREATE TRIGGER stop_discovery BEFORE INSERT ON plugin_meta BEGIN SELECT RAISE(ABORT,'discovery interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	m := plugin.NewHost(cfg)
	defer m.Close()
	if err := m.Load(cfg.Dir); err == nil || !strings.Contains(err.Error(), "discovery interrupted") {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("DROP TRIGGER stop_discovery"); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"label": "updated", "token": rand.Text()}
	if _, err := m.SavePluginConfig(ctx, "repair", input); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("missing metadata was accepted", err)
	}
	if _, err := db.GetPluginMeta(ctx, "repair"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := db.GetPluginSecret(ctx, "repair", "token"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("orphan ciphertext", err)
	}
	if err := m.Reload(ctx, "repair"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := m.SavePluginConfig(ctx, "repair", input); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Reload(ctx, "repair"); err != nil {
		t.Fatal(err)
	}
	if view, err := m.PluginConfig("repair"); err != nil || view.Values["label"] != "updated" || view.Values["token"] != "********" {
		t.Fatal("repair lost configuration", err)
	}
}

func TestReviewOldSchemaRepair(t *testing.T) {
	const old = `{"name":"repair","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"},%s}}}}`
	next := strings.Replace(repairManifest, "1.0.0", "2.0.0", 1)
	for _, tc := range []struct{ name, fields, values string }{
		{"list", `"list":{"type":"array","items":{"type":"string","format":"secret"}}`, `"list":[%q]`},
		{"case", `"Key":{"format":"secret"},"key":{"x-ui":"password"}`, `"Key":%q,"key":"other"`},
		{"nested", `"obj":{"type":"object","properties":{"list":{"type":"array","items":{"x-ui":"password"}}}}`, `"obj":{"list":[%q]}`},
	} {
		for _, mode := range []string{"managed", "manual", "rotation", "cleared"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				ctx := t.Context()
				cfg, db := repairHostConfig(t)
				manifest := fmt.Sprintf(old, tc.fields)
				pluginFiles(t, cfg.Dir, "repair", manifest, "void 0")
				clean := []byte(`{"label":"keep"}`)
				body := clean
				value := rand.Text()
				if mode == "rotation" {
					body = fmt.Appendf(nil, `{"label":"keep",`+tc.values+`}`, value)
				}
				if mode == "cleared" {
					body = []byte(map[string]string{
						"list":   `{"label":"keep","list":[]}`,
						"case":   `{"label":"keep","Key":"","key":null}`,
						"nested": `{"label":"keep","obj":{"list":[]}}`,
					}[tc.name])
				}
				meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(manifest), Config: body}
				if err := db.UpsertPluginMeta(ctx, meta); err != nil {
					t.Fatal(err)
				}
				if err := db.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
					t.Fatal(err)
				}
				m := loadPluginHost(t, cfg)
				if list := m.List(); len(list) != 1 || list[0].State != "error" {
					t.Fatal("invalid declaration was activated", list)
				}
				if err := m.Enable(ctx, "repair"); err == nil {
					t.Fatal("enabled old package")
				}
				if err := installRepair(t, m, manifest); err == nil {
					t.Fatal("installed old package")
				}
				if mode == "rotation" {
					if err := installRepair(t, m, next); err == nil || !strings.Contains(err.Error(), "rotate") || strings.Contains(err.Error(), value) {
						t.Fatal("unsafe upgrade or missing remediation")
					}
					if raw, err := db.GetPluginConfig(ctx, "repair"); err != nil || !bytes.Equal(body, raw) {
						t.Fatal("old values not preserved", err)
					}
					if err := db.SetPluginConfig(ctx, "repair", clean); err != nil {
						t.Fatal(err)
					}
					if tc.name == "case" {
						ct, nonce, err := cfg.SecretBox.SealString(value)
						if err != nil {
							t.Fatal(err)
						}
						if err := db.SetPluginSecret(ctx, "repair", "key", store.PluginSecret{Ciphertext: ct, Nonce: nonce}); err != nil {
							t.Fatal(err)
						}
						if err := installRepair(t, m, next); err == nil || !strings.Contains(err.Error(), "rotate") {
							t.Fatal("ignored ambiguous ciphertext", err)
						}
						if err := db.DeletePluginSecret(ctx, "repair", "key"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if mode == "manual" {
					pluginFiles(t, cfg.Dir, "repair", next, "void 0")
					if err := m.Reload(ctx, "repair"); err != nil {
						t.Fatal(err)
					}
				} else if err := installRepair(t, m, next); err != nil {
					t.Fatal(err)
				}
				if st := m.List()[0]; !st.Enabled || st.Version != "2.0.0" {
					t.Fatal(st)
				}
				view, err := m.PluginConfig("repair")
				if err != nil || view.Values["label"] != "keep" {
					t.Fatal("lost unrelated field", err)
				}
				if mode == "rotation" {
					replacement := rand.Text()
					if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "keep", "token": replacement}); err != nil {
						t.Fatal(err)
					}
					secret, err := db.GetPluginSecret(ctx, "repair", "token")
					if err != nil {
						t.Fatal(err)
					}
					if got, err := cfg.SecretBox.OpenString(secret.Ciphertext, secret.Nonce); err != nil || got != replacement {
						t.Fatal("rotation failed", err)
					}
				}
			})
		}
	}
}
