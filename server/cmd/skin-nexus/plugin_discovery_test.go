package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

type discoveryFault struct {
	pluginStore
	failList        bool
	failRead, reads int
}

func (s *discoveryFault) ListEnabledPlugins(ctx context.Context) ([]string, error) {
	if s.failList {
		return nil, errors.New("enabled list unavailable")
	}
	return s.pluginStore.ListEnabledPlugins(ctx)
}

func (s *discoveryFault) GetPluginMeta(ctx context.Context, name string) (plugin.PluginMetaRecord, bool, error) {
	s.reads++
	if s.reads == s.failRead {
		return plugin.PluginMetaRecord{}, false, errors.New("metadata unavailable")
	}
	return s.pluginStore.GetPluginMeta(ctx, name)
}

func assertAllUnavailable(t *testing.T, m *plugin.Manager) {
	t.Helper()
	for _, kind := range []string{"auth.join.check", "auth.login.check", "profile.update.check", "user.registration.check", "player.rename.check", "player.owner.check", "texture.upload.check", "texture.delete.check"} {
		var g *plugin.GuardError
		if err := m.CheckGuard(t.Context(), kind, plugin.EventPayload{}); !errors.As(err, &g) || g.Code != "plugin.guard_unavailable" {
			t.Fatalf("%s escaped unavailable guards: %v", kind, err)
		}
	}
}

func TestReviewReadFailure(t *testing.T) {
	for _, mode := range []string{"second metadata read", "enabled list", "first metadata read"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, db, m := activePolicy(t)
			m.Close()
			if err := os.RemoveAll(filepath.Join(cfg.Dir, "policy")); err != nil {
				t.Fatal(err)
			}
			st := &discoveryFault{pluginStore: pluginStore{st: db}, failList: mode == "enabled list", failRead: 2}
			if mode == "first metadata read" {
				st.failRead = 1
			}
			cfg.Store = st
			m = plugin.NewHost(cfg)
			defer m.Close()
			err := m.Load(cfg.Dir)
			if st.failList {
				if err == nil || !strings.Contains(err.Error(), "enabled list unavailable") {
					t.Fatal(err)
				}
				assertAllUnavailable(t, m)
				if err := m.SetGuardsBypassed(ctx, true); err != nil {
					t.Fatal(err)
				}
				assertPolicy(t, m, "")
				if err := m.SetGuardsBypassed(ctx, false); err != nil {
					t.Fatal(err)
				}
				assertAllUnavailable(t, m)
				st.failList = false
			} else if err != nil {
				t.Fatal(err)
			} else if st.failRead == 1 {
				assertAllUnavailable(t, m)
			} else {
				assertPolicy(t, m, "plugin.guard_unavailable")
				// A missing tree requires only one metadata read. Exercise
				// the fault even if it lands on a second discovery pass.
				if st.reads < 2 {
					if err := m.Load(cfg.Dir); err != nil {
						t.Fatal(err)
					}
				}
				if st.reads < 2 {
					t.Fatal("fault was never injected")
				}
				assertPolicy(t, m, "plugin.guard_unavailable")
			}
			if v, ok, err := db.GetOption(ctx, "plugin_enabled:policy"); err != nil || !ok || v != "1" || m.GuardsBypassed(ctx) {
				t.Fatal(v, ok, err)
			}
			st.failRead = 0
			if err := m.Load(cfg.Dir); err != nil {
				t.Fatal(err)
			}
			assertPolicy(t, m, "plugin.guard_unavailable")
			if err := m.Disable(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			assertPolicy(t, m, "")
		})
	}
}

func TestMissingMetadataRepairCannotAuthorizeCandidate(t *testing.T) {
	ctx := t.Context()
	cfg, db, m := activePolicy(t)
	m.Close()
	if _, err := db.DB().ExecContext(ctx, "DELETE FROM plugin_meta WHERE name='policy'"); err != nil {
		t.Fatal(err)
	}
	// A bad replacement with no guard permission must not turn the first
	// failed startup's repair row into proof that no policy was active.
	manifest := strings.Replace(policyManifest, `"auth:guards"`, `"config"`, 1)
	pluginFiles(t, cfg.Dir, "policy", manifest, `throw Error("rejected")`)
	for range 2 {
		m = loadPluginHost(t, cfg)
		assertAllUnavailable(t, m)
		m.Close()
	}
	// An actual commit with an empty scope can release the fallback.
	pluginFiles(t, cfg.Dir, "policy", manifest, "void 0")
	m = loadPluginHost(t, cfg)
	if list := m.List(); len(list) != 1 || !list[0].Enabled {
		t.Fatal(list)
	}
	assertPolicy(t, m, "")
	m.Close()
	if err := os.RemoveAll(filepath.Join(cfg.Dir, "policy")); err != nil {
		t.Fatal(err)
	}
	assertPolicy(t, loadPluginHost(t, cfg), "")
}

func TestReviewLegacyScope(t *testing.T)           { checkRejectedScope(t, true) }
func TestReviewFailedActivationScope(t *testing.T) { checkRejectedScope(t, false) }

func checkRejectedScope(t *testing.T, legacy bool) {
	t.Helper()
	ctx, db, root := t.Context(), pluginDatabase(t), t.TempDir()
	cfg := plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}}
	pluginFiles(t, root, "policy", policyManifest, policyScript)
	if err := db.SetOption(ctx, "plugin_enabled:policy", "1"); err != nil {
		t.Fatal(err)
	}
	if legacy {
		if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "policy", Version: "1.0.0", Manifest: []byte(policyManifest)}); err != nil {
			t.Fatal(err)
		}
	} else {
		m := loadPluginHost(t, cfg)
		assertPolicy(t, m, "plugin.guard_denied")
		m.Close()
	}
	before, err := db.GetPluginMeta(ctx, "policy")
	if err != nil {
		t.Fatal(err)
	}
	const candidate = `{"name":"policy","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":["auth:guards","store:docs"],"store":{"schemaVersion":1}}`
	pluginFiles(t, root, "policy", candidate, `skin.guards.on("profile.update.check",()=>false,{onError:"deny"})
		skin.store.onInstall(()=>{throw Error("reject migration")})`)
	for range 2 {
		m := loadPluginHost(t, cfg)
		if list := m.List(); len(list) != 1 || list[0].Enabled || !strings.Contains(list[0].LastError, "reject migration") {
			t.Fatal(list)
		}
		if legacy {
			assertAllUnavailable(t, m)
		} else {
			assertPolicy(t, m, "plugin.guard_unavailable")
		}
		m.Close()
		after, err := db.GetPluginMeta(ctx, "policy")
		if err != nil || !bytes.Equal(after.Manifest, before.Manifest) {
			t.Fatal("candidate changed committed scope", err)
		}
	}
}

func TestReviewJournalCapacity(t *testing.T) {
	ctx := t.Context()
	cfg, db, m := activePolicy(t)
	m.Close()
	pluginFiles(t, cfg.Dir, "peer", strings.Replace(policyManifest, "policy", "peer", 1), "void 0")
	if err := db.SetOption(ctx, "plugin_enabled:peer", "1"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"pending", "rollback"} {
		dir := filepath.Join(cfg.Dir, ".state", kind)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for i := range 70 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("junk%d.json", i)), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	m = loadPluginHost(t, cfg)
	assertPolicy(t, m, "plugin.guard_denied")
	if list := m.List(); len(list) != 2 || !list[0].Enabled || !list[1].Enabled {
		t.Fatal(list)
	}
	install := func(name string) error {
		manifest := strings.Replace(policyManifest, "policy", name, 1)
		_, err := m.InstallBytes(ctx, activationBundle(t, manifest, "void 0"), plugin.InstallOptions{AcceptUnverified: true, Consent: true})
		return err
	}
	if err := install("healthy"); err != nil || len(m.List()) != 3 {
		t.Fatal("healthy install", err)
	}
	if err := m.Uninstall(ctx, "healthy", true); err != nil || len(m.List()) != 2 {
		t.Fatal("purge", err)
	}
	if err := install("junk0"); err == nil {
		t.Fatal("overwrote pending decision")
	}
	if err := m.Uninstall(ctx, "junk0", true); err == nil {
		t.Fatal("purged uncertain journal")
	}
	m.CleanupOldState(0)
	for _, kind := range []string{"pending", "rollback"} {
		path := filepath.Join(cfg.Dir, ".state", kind, "junk0.json")
		if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
			t.Fatal("lost evidence", kind, err)
		}
	}
	assertPolicy(t, m, "plugin.guard_denied")
	m.Close()
	// Simulate the documented offline quarantine of a verified orphan.
	// The unrelated unresolved records must not block reusing its name.
	quarantine := t.TempDir()
	for _, kind := range []string{"pending", "rollback"} {
		path := filepath.Join(cfg.Dir, ".state", kind, "junk1.json")
		if err := os.Rename(path, filepath.Join(quarantine, kind+".json")); err != nil {
			t.Fatal(err)
		}
	}
	m = loadPluginHost(t, cfg)
	if err := install("junk1"); err != nil {
		t.Fatal("reclaimed name", err)
	}
	if err := m.Uninstall(ctx, "junk1", true); err != nil {
		t.Fatal("purge after quarantine", err)
	}
	assertPolicy(t, m, "plugin.guard_denied")
}
