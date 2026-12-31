package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisabledReloadKeepsStateOnFailure(t *testing.T) {
	m, _, _, root := newInstallHost(t)
	ctx := t.Context()
	writePlugin(t, root, "cdn", cdnManifest, cdnScript)
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	v2 := strings.Replace(cdnManifest, "1.0.0", "2.0.0", 1)
	writePlugin(t, root, "cdn", strings.Replace(v2, "{", `{"minServer":">=9.0.0",`, 1), cdnScript)
	failure := m.Reload(ctx, "cdn")
	if failure == nil {
		t.Fatal("unexpectedly accepted incompatible manifest")
	}
	st := m.statusOf("cdn")
	rec, ok, err := m.platformStore().GetPluginMeta(ctx, "cdn")
	if err != nil || !ok || st.Enabled || st.State != "disabled" || st.Health != "degraded" ||
		rec.Version != "1.0.0" || rec.State != st.State || rec.LastError != failure.Error() || st.LastError != rec.LastError {
		t.Fatalf("reload failure changed disabled state: %+v", st)
	}
	writePlugin(t, root, "cdn", v2, cdnScript)
	if err := m.Reload(ctx, "cdn"); err != nil {
		t.Fatal(err)
	}
	st = m.statusOf("cdn")
	if st.Version != "2.0.0" || st.Health != "disabled" || st.LastError != "" || st.Enabled || m.instances["cdn"].rt != nil {
		t.Fatalf("retry started a disabled plugin or retained an error: %+v", st)
	}
}

func TestFailedRollbackRestoresCurrentAndKeepsBackup(t *testing.T) {
	m, _, _, root := newInstallHost(t)
	ctx := t.Context()
	writePlugin(t, root, "cdn", strings.Replace(cdnManifest, "1.0.0", "2.0.0", 1), cdnScript)
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "cdn"); err != nil {
		t.Fatal(err)
	}
	backup := writePlugin(t, filepath.Join(m.stateDir(), "rollback"), "cdn", cdnManifest, `throw new Error("bad rollback")`)
	if err := m.Rollback(ctx, "cdn"); err == nil || !strings.Contains(err.Error(), "bad rollback") {
		t.Fatalf("expected activation failure, got %v", err)
	}
	st := m.statusOf("cdn")
	rec, ok, err := m.platformStore().GetPluginMeta(ctx, "cdn")
	if err != nil || !ok || rec.Version != "2.0.0" || rec.State != "enabled" ||
		st.Version != rec.Version || !st.Enabled || st.Health != "ok" ||
		m.TextureURL(ctx, "abc", "original", "skin") != "https://cdn.example.com/textures/abc" {
		t.Fatal("failed rollback lost the serving version")
	}
	if _, err := os.Stat(filepath.Join(backup, "plugin.json")); err != nil {
		t.Fatal("failed rollback discarded backup")
	}
	if err := os.WriteFile(filepath.Join(backup, "index.js"), []byte(cdnScript), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(ctx, "cdn"); err != nil {
		t.Fatal(err)
	}
	if st := m.statusOf("cdn"); st.Version != "1.0.0" || !st.Enabled {
		t.Fatalf("retry failed: %+v", st)
	}
}
