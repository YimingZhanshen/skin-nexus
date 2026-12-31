package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func TestGateMissingDeclaration(t *testing.T) {
	for _, mode := range []string{"retained", "omitted", "public-edit", "public-managed", "public-with-box", "unversioned", "wrong-version"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, db := repairHostConfig(t)
			if mode != "public-with-box" {
				cfg.SecretBox = nil
			}
			secret := rand.Text()
			raw := fmt.Appendf(nil, `{"label":"start","group":{"key":%q}}`, secret)
			meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Config: raw}
			switch mode {
			case "retained":
				meta.Manifest = []byte(repairManifest)
			case "wrong-version":
				meta.Manifest = []byte(strings.Replace(repairManifest, "1.0.0", "0.1.0", 1))
			case "unversioned":
				meta.Version = ""
			}
			if err := db.UpsertPluginMeta(ctx, meta); err != nil {
				t.Fatal(err)
			}
			if cfg.SecretBox == nil {
				pluginFiles(t, cfg.Dir, "repair", repairManifest, "void 0")
				m := loadPluginHost(t, cfg)
				if m.List()[0].State != "error" {
					t.Fatal("expected missing key error")
				}
				m.Close()
			}
			next := strings.Replace(repairManifest, `"x-ui":"password"`, `"type":"string"`, 1)
			if mode == "omitted" {
				next = `{"name":"repair","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"}}}}}`
			}
			pluginFiles(t, cfg.Dir, "repair", next, "void 0")
			m := loadPluginHost(t, cfg)
			view, err := m.PluginConfig("repair")
			if err == nil {
				encoded, err := json.Marshal(view)
				if err != nil || bytes.Contains(encoded, []byte(secret)) {
					t.Fatal("unsafe admin view")
				}
			}
			if mode == "public-managed" {
				err = installRepair(t, m, withoutConfig)
			} else {
				_, err = m.SavePluginConfig(ctx, "repair", map[string]any{"label": "edit"})
			}
			if err == nil {
				t.Fatal("untrusted rewrite succeeded")
			}
			data, e := db.GetPluginConfig(ctx, "repair")
			if e != nil || !bytes.Equal(data, raw) {
				t.Fatal("legacy configuration lost", e)
			}
			var count int
			if err := db.DB().QueryRow("SELECT count(*) FROM plugin_secrets WHERE plugin='repair'").Scan(&count); err != nil || count != 0 {
				t.Fatal("unexpected secret write", count, err)
			}
			// Restoring a matching declaration and key allows a lossless retry.
			meta.Version, meta.Manifest = "1.0.0", []byte(repairManifest)
			if err := db.UpsertPluginMeta(ctx, meta); err != nil {
				t.Fatal(err)
			}
			m.Close()
			if cfg.SecretBox == nil {
				cfg.SecretBox, err = plugin.NewSecretBox("", t.TempDir()+"/box")
				if err != nil {
					t.Fatal(err)
				}
			}
			m = loadPluginHost(t, cfg)
			if status := m.List()[0]; status.State == "error" {
				t.Fatal(status.LastError)
			}
			view, err = m.PluginConfig("repair")
			if err != nil || view.Values["label"] != "start" {
				t.Fatal("public data lost", err)
			}
			if err := db.DB().QueryRow("SELECT count(*) FROM plugin_secrets WHERE plugin='repair'").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestGateHistoricalSchema(t *testing.T) {
	const old = `{"name":"repair","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"},%s}}}}`
	next := strings.Replace(repairManifest, "1.0.0", "2.0.0", 1)
	for _, tc := range []struct{ name, fields, cleared, value, key string }{
		{"array-items", `"list":{"type":"array","items":{"type":"string","format":"secret"}}`, "", `"list":[%q]`, "list"},
		{"array-field", `"list":{"type":"array","format":"secret","items":{"type":"string"}}`, "", `"list":[%q]`, "list"},
		{"nested-case", `"group":{"type":"object","default":{},"properties":{"Key":{"format":"secret"},"key":{"x-ui":"password"}}}`, `,"group":{}`, `"group":{"Key":%q}`, "group.Key"},
		{"empty-parent", `"obj":{"type":"object","properties":{"list":{"type":"array","items":{"x-ui":"password"}}}}`, `,"obj":{}`, `"obj":{"list":[%q]}`, "obj.list"},
		{"reserved", `"~nested:former":{"format":"secret"}`, "", `"~nested:former":%q`, "~nested:former"},
	} {
		for _, path := range []string{"managed", "manual"} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				ctx := t.Context()
				cfg, db := repairHostConfig(t)
				manifest := fmt.Sprintf(old, tc.fields)
				pluginFiles(t, cfg.Dir, "repair", manifest, "void 0")
				secret := rand.Text()
				body := fmt.Appendf(nil, `{"label":"keep",`+tc.value+`}`, secret)
				meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(manifest), Config: body}
				if err := db.UpsertPluginMeta(ctx, meta); err != nil {
					t.Fatal(err)
				}
				if err := db.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
					t.Fatal(err)
				}
				m := loadPluginHost(t, cfg)
				if m.List()[0].State != "error" {
					t.Fatal("old declaration passed strict validation")
				}
				if path == "manual" {
					pluginFiles(t, cfg.Dir, "repair", next, "void 0")
				}
				upgrade := func() error {
					if path == "managed" {
						return installRepair(t, m, next)
					}
					return m.Reload(ctx, "repair")
				}
				refused := func() {
					t.Helper()
					if err := upgrade(); err == nil || !strings.Contains(err.Error(), "rotate") || strings.Contains(err.Error(), secret) {
						t.Fatal("missing safe refusal")
					}
					raw, err := db.GetPluginConfig(ctx, "repair")
					if err != nil || !bytes.Equal(raw, body) {
						t.Fatal("legacy JSON was changed", err)
					}
				}
				refused()
				body = []byte(`{"label":"keep"` + tc.cleared + `}`)
				if err := db.SetPluginConfig(ctx, "repair", body); err != nil {
					t.Fatal(err)
				}
				key := tc.key
				if strings.Contains(key, ".") {
					encoded, _ := json.Marshal(strings.Split(key, "."))
					key = fmt.Sprintf("~nested:%x", sha256.Sum256(encoded))
				}
				ct, nonce, err := cfg.SecretBox.SealString(secret)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.SetPluginSecret(ctx, "repair", key, store.PluginSecret{Ciphertext: ct, Nonce: nonce}); err != nil {
					t.Fatal(err)
				}
				refused()
				if err := db.DeletePluginSecret(ctx, "repair", key); err != nil {
					t.Fatal(err)
				}
				if err := upgrade(); err != nil {
					t.Fatal(err)
				}
				if status := m.List()[0]; !status.Enabled || status.Version != "2.0.0" {
					t.Fatal(status)
				}
				view, err := m.PluginConfig("repair")
				if err != nil || view.Values["label"] != "keep" {
					t.Fatal("lost unrelated field", err)
				}
				raw, err := db.GetPluginConfig(ctx, "repair")
				if err != nil || bytes.Contains(raw, []byte(`"obj"`)) || !bytes.Contains(raw, []byte(`"label":"keep"`)) {
					t.Fatal("unexpected public configuration", err)
				}
				if _, err := db.GetPluginSecret(ctx, "repair", key); !errors.Is(err, store.ErrNotFound) {
					t.Fatal("cleared secret returned", err)
				}
			})
		}
	}
}
