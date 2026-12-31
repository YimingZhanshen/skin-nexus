package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type failingOutput struct {
	ops               string
	syncErr, closeErr error
}

func (f *failingOutput) Sync() error  { f.ops += "sync "; return f.syncErr }
func (f *failingOutput) Close() error { f.ops += "close"; return f.closeErr }

func TestDurableWriteErrors(t *testing.T) {
	writeErr, syncErr, closeErr := errors.New("write"), errors.New("sync"), errors.New("close")
	for _, tc := range []struct {
		write, sync error
		ops         string
	}{
		{writeErr, nil, "close"}, {nil, syncErr, "sync close"}, {nil, nil, "sync close"},
	} {
		f := &failingOutput{syncErr: tc.sync, closeErr: closeErr}
		err := finishFile(f, tc.write)
		if f.ops != tc.ops || !errors.Is(err, closeErr) || tc.write != nil && !errors.Is(err, tc.write) || tc.sync != nil && !errors.Is(err, tc.sync) {
			t.Fatal(f.ops, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "data")
	if err := syncDir(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing directory", err)
	}
	if err := writeRecord(path, map[string]bool{"ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := syncDir(path); err == nil {
		t.Fatal("accepted non-directory")
	}
}

func TestPurgeAndBootRespectLiveStageLocks(t *testing.T) {
	root := putPlugin(t, "demo", `{"name":"demo","version":"1.0.0","hookApi":2,"entrypoint":"index.js"}`, "void 0")
	cfg := RuntimeConfig{Dir: root}
	m := NewHost(cfg)
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureInstallDirs(); err != nil {
		t.Fatal(err)
	}
	stage := func(name string, active bool) *stageLease {
		t.Helper()
		s, err := m.newStage(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.path, "bundle.zip"), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
		if active {
			t.Cleanup(s.release)
		} else if err := s.file.Close(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	abandoned, other := stage("demo", false), stage("demo2", false)
	active, upload := stage("demo2", true), stage(uploadOwner, true)
	anonymous := stage(uploadOwner, false)
	dir := filepath.Dir(active.path)
	unknown := filepath.Join(dir, "operator")
	legacyTree := filepath.Join(dir, txID())
	legacyZIP := filepath.Join(dir, "inspect-123.zip")
	for _, path := range []string{unknown, legacyTree} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(legacyZIP, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(exists bool, paths ...string) {
		t.Helper()
		for _, p := range paths {
			if _, err := os.Lstat(p); (exists && err != nil) || (!exists && !os.IsNotExist(err)) {
				t.Fatalf("expected %s present=%t: %v", filepath.Base(p), exists, err)
			}
		}
	}
	if err := m.Uninstall(t.Context(), "demo", true); err != nil {
		t.Fatal(err)
	}
	check(false, abandoned.path, abandoned.file.Name(), anonymous.path)
	check(true, other.path, active.path, upload.path, unknown, legacyTree, legacyZIP)
	// A second manager has no process-local admission state in common.
	peer := NewHost(cfg)
	defer peer.Close()
	if err := peer.Load(root); err != nil {
		t.Fatal(err)
	}
	check(false, other.path, other.file.Name(), legacyTree, legacyZIP)
	check(true, active.path, upload.path, unknown, active.file.Name(), upload.file.Name())
}

func TestDisplacedRollbackSurvivesFailedPromotion(t *testing.T) {
	m, _, _, _ := newInstallHost(t)
	ctx := t.Context()
	install := func(version string) {
		t.Helper()
		if _, err := m.InstallBundle(ctx, makeUnsignedBundle(t, t.TempDir(), "demo", version), InstallOptions{AcceptUnverified: true}); err != nil {
			t.Fatal(err)
		}
	}
	install("1.0.0")
	install("2.0.0")
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	// Prevent the second displacement, after the old directory moved
	// but before its receipt could move. SQL still commits generation 3.
	pending := filepath.Join(m.stateDir(), "pending", "demo")
	blocker := filepath.Join(pending, "previous.json")
	m.cfg.Audit = func(_ context.Context, action string, _ map[string]any) {
		if action == "plugin_loaded" {
			if err := os.Mkdir(blocker, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	install("3.0.0")
	if !m.instances["demo"].cleanupPending {
		t.Fatal("publication barrier failure not reported")
	}
	if _, err := os.Stat(filepath.Join(pending, "previous", "plugin.json")); err != nil {
		t.Fatal("destroyed old rollback", err)
	}
	if _, err := os.Stat(filepath.Join(pending, "tree", "plugin.json")); err != nil {
		t.Fatal("lost pending rollback", err)
	}
	if _, err := m.pendingIntent("demo"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	m.cfg.Audit = nil
	m.Close()
	restart := NewHost(m.cfg)
	defer restart.Close()
	if err := restart.Load(m.cfg.Dir); err != nil {
		t.Fatal(err)
	}
	if err := restart.Rollback(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	if st := restart.statusOf("demo"); st == nil || st.Version != "2.0.0" {
		t.Fatal("wrong rollback generation", st)
	}
	for _, p := range []string{pending, pending + ".json"} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("left journal state", p, err)
		}
	}
}
