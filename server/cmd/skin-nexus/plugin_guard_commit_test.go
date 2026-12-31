package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
)

type offlineActivation struct{ *lostCommitStore }

func (s *offlineActivation) GetPluginMeta(ctx context.Context, name string) (plugin.PluginMetaRecord, bool, error) {
	if s.unavailable {
		return plugin.PluginMetaRecord{}, false, errors.New("metadata unavailable")
	}
	return s.pluginStore.GetPluginMeta(ctx, name)
}

func TestGateScopeAfterCommit(t *testing.T) {
	for _, mode := range []string{"boot", "reload", "managed", "enable"} {
		t.Run(mode, func(t *testing.T) {
			ctx, root, db := t.Context(), t.TempDir(), pluginDatabase(t)
			st := &offlineActivation{&lostCommitStore{pluginStore: pluginStore{st: db}, loseReply: true}}
			cfg := plugin.RuntimeConfig{Dir: root, Store: st}
			pluginFiles(t, root, "policy", policyManifest, "void 0")
			m := loadPluginHost(t, cfg)
			if mode != "enable" {
				if err := m.Enable(ctx, "policy"); err != nil {
					t.Fatal(err)
				}
				meta, err := db.GetPluginMeta(ctx, "policy")
				if err != nil || !bytes.Contains(meta.Manifest, []byte(`"guardPolicies":{}`)) {
					t.Fatal("missing empty committed policy", err)
				}
			}
			assertPolicy(t, m, "")
			next := strings.Replace(policyManifest, "1.0.0", "2.0.0", 1)
			st.afterCommit = func() {
				st.unavailable = true
				assertAllUnavailable(t, m) // SQL has committed, reply still pending
			}
			var err error
			if mode == "managed" {
				_, err = m.InstallBytes(ctx, activationBundle(t, next, policyScript), plugin.InstallOptions{AcceptUnverified: true, Consent: true})
			} else {
				pluginFiles(t, root, "policy", next, policyScript)
				switch mode {
				case "boot":
					m.Close()
					m = plugin.NewHost(cfg)
					defer m.Close()
					err = m.Load(root)
				case "enable":
					err = m.Enable(ctx, "policy")
				case "reload":
					err = m.Reload(ctx, "policy")
				}
			}
			if err == nil || !strings.Contains(err.Error(), "outcome unknown") || !st.unavailable {
				t.Fatal("lost acknowledgement not injected", err)
			}
			meta, err := db.GetPluginMeta(ctx, "policy")
			if err != nil || meta.Version != "2.0.0" || meta.State != "enabled" ||
				!bytes.Contains(meta.Manifest, []byte(`"auth.join.check":true`)) || m.GuardsBypassed(ctx) {
				t.Fatal("missing durable policy", err)
			}
			assertAllUnavailable(t, m)
			if err := m.Reload(ctx, "policy"); err == nil {
				t.Fatal("reloaded with an unresolved ledger")
			}
			assertAllUnavailable(t, m)
			st.unavailable = false
			assertAllUnavailable(t, m)
			if err := m.Load(root); err != nil {
				t.Fatal(err)
			}
			assertPolicy(t, m, "plugin.guard_denied")
		})
	}
}

type rejectActivation struct {
	pluginStore
	reject bool
}

func (s *rejectActivation) UpsertPluginMeta(ctx context.Context, p plugin.PluginMetaRecord) error {
	if s.reject {
		s.reject = false
		return errors.New("metadata write failed")
	}
	return s.pluginStore.UpsertPluginMeta(ctx, p)
}

func TestGateRejectedRestore(t *testing.T) {
	for _, mode := range []string{"rejected", "same-version", "unloaded-edit", "disabled-in-sql", "different-entrypoint", "reordered-schema", "unchanged"} {
		t.Run(mode, func(t *testing.T) {
			ctx, db, root := t.Context(), pluginDatabase(t), t.TempDir()
			st := &rejectActivation{pluginStore: pluginStore{st: db}}
			cfg := plugin.RuntimeConfig{Dir: root, Store: st}
			manifest := policyManifest
			if mode == "reordered-schema" {
				manifest = strings.Replace(manifest, `["auth:guards"]`, `["auth:guards","config"],"config":{"schema":{"type":"object","properties":{}}}`, 1)
			}
			pluginFiles(t, root, "policy", manifest, policyScript)
			m := loadPluginHost(t, cfg)
			if err := m.Enable(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			before, err := db.GetPluginMeta(ctx, "policy")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "disabled-in-sql" {
				if err := db.UpdatePluginState(ctx, "policy", "disabled", ""); err != nil {
					t.Fatal(err)
				}
			} else if mode == "different-entrypoint" || mode == "reordered-schema" {
				from, to := "index.js", "other.js"
				if mode == "reordered-schema" {
					from, to = `"type":"object","properties":{}`, `"properties":{},"type":"object"`
				}
				if !bytes.Contains(before.Manifest, []byte(from)) {
					t.Fatal("missing manifest fixture")
				}
				before.Manifest = bytes.Replace(before.Manifest, []byte(from), []byte(to), 1)
				if err := db.UpsertPluginMeta(ctx, *before); err != nil {
					t.Fatal(err)
				}
			} else if mode != "unchanged" {
				next := policyManifest
				if mode != "same-version" {
					next = strings.Replace(next, "1.0.0", "2.0.0", 1)
				}
				pluginFiles(t, root, "policy", next, `skin.guards.on("profile.update.check",()=>false,{onError:"deny"})`)
				if mode != "unloaded-edit" {
					st.reject = true
					if err := m.Reload(ctx, "policy"); err == nil || !strings.Contains(err.Error(), "metadata write failed") {
						t.Fatal("expected metadata rejection", err)
					}
				}
			}
			assertPolicy(t, m, "plugin.guard_denied")
			v3 := strings.Replace(policyManifest, "1.0.0", "3.0.0", 1)
			_, err = m.InstallBytes(ctx, activationBundle(t, v3, `throw Error("reject v3")`), plugin.InstallOptions{AcceptUnverified: true, Consent: true})
			if err == nil || !strings.Contains(err.Error(), "reject v3") {
				t.Fatal(err)
			}
			meta, err := db.GetPluginMeta(ctx, "policy")
			if err != nil || meta.Version != "1.0.0" || !bytes.Equal(meta.Manifest, before.Manifest) || m.GuardsBypassed(ctx) {
				t.Fatal("committed policy was replaced", err)
			}
			status := m.List()[0]
			if mode == "unchanged" || mode == "reordered-schema" {
				if !status.Enabled || status.Version != "1.0.0" {
					t.Fatal(status)
				}
				assertPolicy(t, m, "plugin.guard_denied")
				return
			}
			if status.State != "error" || status.Enabled || status.Version == "2.0.0" {
				t.Fatal(status)
			}
			assertPolicy(t, m, "plugin.guard_unavailable") // profile.update must still be allowed
		})
	}
}
