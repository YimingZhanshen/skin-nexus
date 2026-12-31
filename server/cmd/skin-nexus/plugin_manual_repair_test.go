package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func TestAuditMixedHistoricalRepair(t *testing.T) {
	const old = `{"name":"repair","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"list":{"type":"array","items":{"format":"secret"}},"group":{"type":"object","properties":{"key":{"format":"secret"}}},"label":{"type":"string"}}}}}`
	const next = `{"name":"repair","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"}}}}}`
	for _, path := range []string{"manual", "managed", "manual sibling", "managed sibling"} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			cfg, db := repairHostConfig(t)
			old, next := old, next
			rawConfig, want := `{"label":"keep","group":{}}`, `{"label":"keep"}`
			if strings.HasSuffix(path, " sibling") {
				old = strings.Replace(old, `"key":`, `"public":{"type":"string"},"key":`, 1)
				next = strings.Replace(next, `"label":`, `"group":{"type":"object","properties":{"public":{"type":"string"}}},"label":`, 1)
				rawConfig = `{"group":{"public":"retain"},"label":"keep"}`
				want = rawConfig
			}
			pluginFiles(t, cfg.Dir, "repair", old, "void 0")
			if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(old), Config: []byte(rawConfig)}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
				t.Fatal(err)
			}
			m := loadPluginHost(t, cfg)
			if m.List()[0].State != "error" {
				t.Fatal("accepted invalid schema")
			}
			if strings.HasPrefix(path, "manual") {
				pluginFiles(t, cfg.Dir, "repair", next, "void 0")
				if err := m.Reload(ctx, "repair"); err != nil {
					t.Fatal(err)
				}
			} else if err := installRepair(t, m, next); err != nil {
				t.Fatal(err)
			}
			if v, err := m.PluginConfig("repair"); err != nil || v.Values["label"] != "keep" || !m.List()[0].Enabled {
				t.Fatal("public value lost", err)
			}
			if raw, err := db.GetPluginConfig(ctx, "repair"); err != nil || string(raw) != want {
				t.Fatal("unexpected durable values", err)
			}
		})
	}
}

func TestAuditManualRepair(t *testing.T) {
	const v1 = `{"name":"policy","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","auth:guards"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"}}}}}`
	for _, mode := range []string{"public", "secret", "failed save", "changed files", "restart before reload"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, db := repairHostConfig(t)
			first := v1
			input := map[string]any{"label": "keep"}
			if mode == "secret" || mode == "failed save" {
				first = strings.Replace(first, `"label":`, `"token":{"format":"secret"},"label":`, 1)
				input["token"] = rand.Text()
			}
			pluginFiles(t, cfg.Dir, "policy", first, policyScript)
			m := loadPluginHost(t, cfg)
			if _, err := m.SavePluginConfig(ctx, "policy", input); err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			m.Close()
			meta := func() *store.PluginMeta {
				t.Helper()
				row, err := db.GetPluginMeta(ctx, "policy")
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			before := meta()
			next := strings.Replace(first, "1.0.0", "2.0.0", 1)
			next = strings.Replace(next, `"properties":{`, `"required":["added"],"properties":{"added":{"type":"string"},`, 1)
			next = strings.Replace(next, `"auth:guards"`, `"auth:guards","store:kv"`, 1)
			const script = `if(skin.config.get("label")!=="keep" || skin.config.get("added")!=="new") throw Error("incomplete config")
skin.guards.on("profile.update.check",()=>false,{onError:"deny"})`
			pluginFiles(t, cfg.Dir, "policy", next, script)
			m = loadPluginHost(t, cfg)
			if status := m.List()[0]; status.Enabled || !strings.Contains(status.LastError, "added: required") {
				t.Fatal(status)
			}
			assertPolicy(t, m, "plugin.guard_unavailable")
			form, err := m.PluginConfig("policy")
			if err != nil || form.Values["label"] != "keep" || (form.Values["token"] == "********") != (input["token"] != nil) {
				t.Fatal("missing prefill", err)
			}
			if _, err := m.SavePluginConfig(ctx, "policy", form.Values); err == nil {
				t.Fatal("incomplete repair accepted")
			}
			checkUnchanged := func() {
				t.Helper()
				if got := meta(); !bytes.Equal(got.Config, before.Config) || !bytes.Equal(got.Manifest, before.Manifest) {
					t.Fatal("partial repair committed")
				}
			}
			checkUnchanged()
			form.Values["added"] = "new"
			if mode == "failed save" {
				if _, err := db.DB().Exec(`CREATE TRIGGER stop_repair BEFORE UPDATE OF manifest ON plugin_meta BEGIN SELECT RAISE(ABORT,'repair refused'); END`); err != nil {
					t.Fatal(err)
				}
				form.Values["token"] = rand.Text()
				if _, err := m.SavePluginConfig(ctx, "policy", form.Values); err == nil || !strings.Contains(err.Error(), "repair refused") {
					t.Fatal("did not roll back", err)
				}
				checkUnchanged()
				if _, err := db.DB().Exec("DROP TRIGGER stop_repair"); err != nil {
					t.Fatal(err)
				}
				form.Values["token"] = "********"
			}
			if _, err := m.SavePluginConfig(ctx, "policy", form.Values); err != nil {
				t.Fatal(err)
			}
			checkPending := func() {
				t.Helper()
				got := meta()
				var old, pending map[string]json.RawMessage
				if json.Unmarshal(before.Manifest, &old) != nil || json.Unmarshal(got.Manifest, &pending) != nil {
					t.Fatal("invalid metadata")
				}
				for _, k := range []string{"version", "permissions", "entrypoint", "treeSHA", "guardPolicies"} {
					if !bytes.Equal(old[k], pending[k]) {
						t.Fatal("promoted candidate", k)
					}
				}
				if got.Version != "1.0.0" || got.State != "error" || !bytes.Contains(got.Manifest, []byte(`"added"`)) || !bytes.Contains(got.Config, []byte(`"added":"new"`)) || bytes.Contains(got.Config, []byte("token")) || m.List()[0].Enabled {
					t.Fatal("inconsistent repair")
				}
				assertPolicy(t, m, "plugin.guard_unavailable")
			}
			checkPending()
			if mode == "changed files" {
				pluginFiles(t, cfg.Dir, "policy", first, policyScript)
				if err := m.Reload(ctx, "policy"); err == nil {
					t.Fatal("accepted incompatible files")
				}
				checkPending()
				pluginFiles(t, cfg.Dir, "policy", next, `throw Error("reject candidate")`)
				if err := m.Reload(ctx, "policy"); err == nil || !strings.Contains(err.Error(), "reject candidate") {
					t.Fatal("script should fail", err)
				}
				checkPending()
				pluginFiles(t, cfg.Dir, "policy", next, script)
			}
			if mode == "restart before reload" {
				m.Close()
				m = loadPluginHost(t, cfg)
			} else if err := m.Reload(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			for boot := range 2 {
				if boot == 1 {
					m.Close()
					m = loadPluginHost(t, cfg)
				}
				view, err := m.PluginConfig("policy")
				if err != nil || view.Values["label"] != "keep" || view.Values["added"] != "new" || !m.List()[0].Enabled || meta().Version != "2.0.0" {
					t.Fatal("repair lost", err)
				}
				var guard *plugin.GuardError
				if err := m.CheckGuard(ctx, "profile.update.check", plugin.EventPayload{}); !errors.As(err, &guard) || guard.Code != "plugin.guard_denied" {
					t.Fatal("new policy missing", err)
				}
				if input["token"] != nil {
					secret, err := db.GetPluginSecret(ctx, "policy", "token")
					if err != nil || view.Values["token"] != "********" {
						t.Fatal("credential lost", err)
					}
					if v, err := cfg.SecretBox.OpenString(secret.Ciphertext, secret.Nonce); err != nil || v != input["token"] {
						t.Fatal("wrong credential", err)
					}
				}
			}
		})
	}
}

func TestAuditNumberRoundTrip(t *testing.T) {
	cfg, db := repairHostConfig(t)
	const manifest = `{"name":"policy","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","auth:guards"],"config":{"schema":{"type":"object","properties":{"limit":{"type":"number","minimum":1e-3}}}}}`
	pluginFiles(t, cfg.Dir, "policy", manifest, policyScript)
	m := loadPluginHost(t, cfg)
	if err := m.Enable(t.Context(), "policy"); err != nil {
		t.Fatal(err)
	}
	before, err := db.GetPluginMeta(t.Context(), "policy")
	if err != nil || !bytes.Contains(before.Manifest, []byte("1e-3")) {
		t.Fatal("missing exponent", err)
	}
	before.Manifest = bytes.Replace(before.Manifest, []byte("1e-3"), []byte("0.001"), 1)
	if err := db.UpsertPluginMeta(t.Context(), *before); err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(manifest, "1.0.0", "2.0.0", 1)
	_, err = m.InstallBytes(t.Context(), activationBundle(t, next, `throw Error("reject upgrade")`), plugin.InstallOptions{AcceptUnverified: true, Consent: true})
	if err == nil || !strings.Contains(err.Error(), "reject upgrade") || !m.List()[0].Enabled || m.List()[0].Version != "1.0.0" {
		t.Fatal("old generation not restored", err)
	}
	assertPolicy(t, m, "plugin.guard_denied")
}
