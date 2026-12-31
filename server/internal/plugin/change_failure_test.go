package plugin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestChangeFailurePersistsPublishedVersion(t *testing.T) {
	v2 := strings.Replace(cdnManifest, "1.0.0", "2.0.0", 1)
	for _, tc := range []struct {
		name, manifest, script, reason string
	}{
		{"manifest", "{", cdnScript, "plugin.json"},
		{"prepare", strings.Replace(v2, "{", `{"minServer":">=9.0.0",`, 1), cdnScript, "9.0.0"},
		{"start", v2, `throw new Error("candidate failed")`, "candidate failed"},
	} {
		for _, operation := range []string{"enable", "reload"} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				root := putPlugin(t, "cdn", cdnManifest, cdnScript)
				store := newMemPlatformStore()
				m := NewHost(RuntimeConfig{Dir: root, HostVersion: "0.4.0", Store: store})
				defer m.Close()
				if err := m.Load(root); err != nil {
					t.Fatal(err)
				}
				change := m.Enable
				wantState, wantHealth, wantStored := "error", "error", "error"
				if operation == "reload" {
					if err := m.Enable(ctx, "cdn"); err != nil {
						t.Fatal(err)
					}
					m.instances["cdn"].rt.record(errors.New("earlier hook error"))
					change = m.Reload
					wantState, wantHealth, wantStored = "loaded", "degraded", "enabled"
				}
				old := m.instances["cdn"]
				writePlugin(t, root, "cdn", tc.manifest, tc.script)
				failure := change(ctx, "cdn")
				if failure == nil || !strings.Contains(failure.Error(), tc.reason) {
					t.Fatalf("unexpected failure: %v", failure)
				}
				status := m.List()[0]
				if m.instances["cdn"] != old || status.Version != "1.0.0" || status.State != wantState ||
					status.Enabled != (operation == "reload") || status.Health != wantHealth || status.LastError != failure.Error() {
					t.Fatalf("wrong live state: %+v", status)
				}
				rec, ok, err := store.GetPluginMeta(ctx, "cdn")
				if err != nil || !ok || rec.Version != status.Version || rec.State != wantStored ||
					rec.LastError != failure.Error() || rec.UpdatedAt != status.UpdatedAt {
					t.Fatalf("stored version %q, state %q, error %q (ok=%t err=%v)", rec.Version, rec.State, rec.LastError, ok, err)
				}
				if operation == "reload" && m.TextureURL(ctx, "abc", "unmodified", "skin") != "https://cdn.example.com/textures/abc" {
					t.Fatal("failed reload lost the working filter")
				}
				writePlugin(t, root, "cdn", v2, cdnScript)
				if err := change(ctx, "cdn"); err != nil {
					t.Fatal(err)
				}
				status = m.List()[0]
				rec, ok, err = store.GetPluginMeta(ctx, "cdn")
				if err != nil || !ok || rec.State != "enabled" || rec.Version != "2.0.0" || rec.LastError != "" ||
					status.Version != rec.Version || !status.Enabled || status.Health != "ok" || status.LastError != "" {
					t.Fatalf("retry did not clear failure: %+v", status)
				}
			})
		}
	}
}

func TestFailedReloadMetaKeepsOnlyPublicConfig(t *testing.T) {
	m, store, root := newConfigHost(t)
	ctx := t.Context()
	if _, err := m.SavePluginConfig(ctx, "cfg", map[string]any{"name": "site", "token": "test-placeholder"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "cfg"); err != nil {
		t.Fatal(err)
	}
	writePlugin(t, root, "cfg", configPluginManifest, `throw new Error("reload failed")`)
	if err := m.Reload(ctx, "cfg"); err == nil {
		t.Fatal("expected reload error")
	}
	meta, ok, err := store.GetPluginMeta(ctx, "cfg")
	var values map[string]any
	if err != nil || !ok || json.Unmarshal(meta.Config, &values) != nil || values["name"] != "site" {
		t.Fatal("lost public configuration")
	}
	if _, found := values["token"]; found {
		t.Fatal("secret field was written to public metadata")
	}
}
