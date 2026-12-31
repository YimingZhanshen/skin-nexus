package plugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

func TestPendingReinstallWithoutPreviousTree(t *testing.T) {
	m, ring, priv, root := newInstallHost(t)
	ctx := t.Context()
	path := makeSignedBundle(t, t.TempDir(), "demo", "1.0.0", ring, priv, "test")
	opts := InstallOptions{Source: "market"}
	if _, err := m.InstallBundle(ctx, path, opts); err != nil {
		t.Fatal(err)
	}
	origin, err := m.currentOrigin(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(ctx, "demo", false); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := m.platformStore().GetPluginMeta(ctx, "demo"); err != nil || !ok || !origin.matches(rec) {
		t.Fatal("missing retained SQL metadata", rec, err)
	}
	writePlugin(t, root, "cdn", cdnManifest, cdnScript)
	writePlugin(t, root, "broken", strings.ReplaceAll(cdnManifest, "cdn", "broken"), "void 0")
	for _, name := range []string{"cdn", "broken"} {
		if err := m.setEnabledOption(ctx, name, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeRecord(m.swapPath("pending", "demo"), swapIntent{Incoming: origin, ID: txID()}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.swapPath("pending", "broken"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	m.Close()
	m = NewHost(m.cfg)
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.swapPath("pending", "demo")); !os.IsNotExist(err) {
		t.Fatal("journal survived", err)
	}
	if st := m.statusOf("broken"); st == nil || st.State != "error" || st.Enabled {
		t.Fatal("corrupt plugin loaded", st)
	}
	if err := m.Enable(ctx, "broken"); !errors.Is(err, errSwapUncertain) {
		t.Fatal("enabled before recovery", err)
	}
	if st := m.statusOf("cdn"); st == nil || !st.Enabled {
		t.Fatal("discovery interrupted", st)
	}
	if _, err := m.InstallBundle(ctx, path, opts); err != nil {
		t.Fatal(err)
	}
	if st := m.statusOf("demo"); st == nil || st.Digest != origin.Checksum || st.Enabled {
		t.Fatal(st)
	}
}

func TestRepairOversizedManagedTree(t *testing.T) {
	checkDamagedTreeRepair(t, "oversized", func(path string) {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(maxZipEntryBytes+1), f.Close()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRepairNonregularManagedTree(t *testing.T) {
	checkDamagedTreeRepair(t, "socket", func(path string) {
		// A closed local socket needs no symlink privilege. Keep the bind
		// name short on hosts with long temporary-directory paths.
		t.Chdir(filepath.Dir(filepath.Dir(path)))
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join("demo", "socket"), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSocket == 0 {
			t.Fatal("expected socket", fi, err)
		}
	})
}

func checkDamagedTreeRepair(t *testing.T, entry string, damage func(string)) {
	t.Helper()
	m, ring, priv, root := newInstallHost(t)
	ctx := t.Context()
	path := makeSignedBundle(t, t.TempDir(), "demo", "1.0.0", ring, priv, "test")
	opts := InstallOptions{Source: "market"}
	if _, err := m.InstallBundle(ctx, path, opts); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	m.Close()
	dir := filepath.Join(root, "demo")
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("throw new Error('damaged')"), 0600); err != nil {
		t.Fatal(err)
	}
	damage(filepath.Join(dir, entry))
	m = NewHost(m.cfg)
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if st := m.statusOf("demo"); st.State != "error" || st.Enabled {
		t.Fatal(st)
	}
	if _, err := m.InstallBundle(ctx, path, opts); err != nil {
		t.Fatal(err)
	}
	if st := m.statusOf("demo"); !st.Enabled || st.Trust != TrustVerified {
		t.Fatal(st)
	}
	if copies, err := filepath.Glob(filepath.Join(m.stateDir(), "quarantine", "trash", "*", entry)); err != nil || len(copies) != 1 {
		t.Fatal("no quarantined tree", copies, err)
	}
	if err := m.Rollback(ctx, "demo"); !errors.Is(err, ErrNoRollback) {
		t.Fatal("unverified copy available", err)
	}
}

func TestRollbackRestoresPublicConfig(t *testing.T) {
	t.Run("disabled after config repair", func(t *testing.T) {
		m, _, _ := newConfigHost(t)
		ctx := t.Context()
		if _, err := m.SavePluginConfig(ctx, "cfg", map[string]any{"name": "repaired", "token": txID()}); err != nil {
			t.Fatal(err)
		}
		path := makeUnsignedBundle(t, t.TempDir(), "cfg", "2.0.0")
		if _, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true}); err != nil {
			t.Fatal(err)
		}
		if err := m.Rollback(ctx, "cfg"); err != nil {
			t.Fatal(err)
		}
		if view, err := m.PluginConfig("cfg"); err != nil || view.Values["name"] != "repaired" || view.Values["token"] != "********" {
			t.Fatal("lost admin correction", err)
		}
	})
	m, st, root := newConfigHost(t)
	ctx := t.Context()
	value := txID()
	if _, err := m.SavePluginConfig(ctx, "cfg", map[string]any{"name": "original", "token": value}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "cfg"); err != nil {
		t.Fatal(err)
	}
	path := makeUnsignedBundle(t, t.TempDir(), "cfg", "2.0.0")
	if _, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(m.swapPath("rollback", "cfg"))
	if err != nil || bytes.Contains(raw, []byte(value)) || bytes.Contains(raw, []byte(`"token":`)) || !bytes.Contains(raw, []byte("original")) {
		t.Fatal("unexpected public snapshot", err)
	}
	if raw, _, err := st.GetPluginConfig(ctx, "cfg"); err != nil || string(raw) != "{}" {
		t.Fatal("new config", err)
	}
	m.Close()
	m = NewHost(m.cfg)
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(ctx, "cfg"); err != nil {
		t.Fatal(err)
	}
	if view, err := m.PluginConfig("cfg"); err != nil || view.Values["name"] != "original" || view.Values["token"] != "********" {
		t.Fatal("rollback config", err)
	}
	// A replacement may retain only a subset of the previous schema.
	writeZip(t, path, map[string]string{
		"plugin.json": `{"name":"cfg","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"count":{"type":"integer"}}}}}`,
		"index.js":    "void 0",
	})
	if _, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true}); err != nil {
		t.Fatal(err)
	}
	if raw, _, err := st.GetPluginConfig(ctx, "cfg"); err != nil || string(raw) != `{"count":2}` {
		t.Fatal("retained settings", string(raw), err)
	}
	if err := m.Rollback(ctx, "cfg"); err != nil {
		t.Fatal(err)
	}
	if view, err := m.PluginConfig("cfg"); err != nil || view.Values["name"] != "original" {
		t.Fatal("partial rollback config", err)
	}
}

func TestDisabledRollbackRejectsOlderSchema(t *testing.T) {
	for _, v := range []int{0, 1} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			m, _, _, _ := newInstallHost(t)
			ctx := t.Context()
			makePkg := func(major, schema int) string {
				path := filepath.Join(t.TempDir(), "plugin.zip")
				writeZip(t, path, map[string]string{
					"plugin.json": fmt.Sprintf(`{"name":"demo","version":"%d.0.0","hookApi":2,"entrypoint":"index.js","permissions":["store:docs"],"store":{"schemaVersion":%d}}`, major, schema),
					"index.js":    "void 0",
				})
				return path
			}
			opts := InstallOptions{AcceptUnverified: true, Consent: true}
			first := makePkg(1, v)
			if _, err := m.InstallBundle(ctx, first, opts); err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(ctx, "demo"); err != nil {
				t.Fatal(err)
			}
			if _, err := m.InstallBundle(ctx, makePkg(2, 2), opts); err != nil {
				t.Fatal(err)
			}
			if err := m.Disable(ctx, "demo"); err != nil {
				t.Fatal(err)
			}
			for _, action := range []func() error{
				func() error { return m.Rollback(ctx, "demo") },
				func() error { _, err := m.InstallBundle(ctx, first, opts); return err },
			} {
				if err := action(); err == nil || !strings.Contains(err.Error(), "newer than manifest") {
					t.Fatal(err)
				}
				if st := m.statusOf("demo"); st.Version != "2.0.0" || st.Enabled {
					t.Fatal(st)
				}
				if info, err := loadManifest(filepath.Join(m.stateDir(), "rollback", "demo"), "demo"); err != nil || info.Version != "1.0.0" {
					t.Fatal("consumed backup", err)
				}
				if _, err := os.Stat(m.swapPath("rollback", "demo")); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Enable(ctx, "demo"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAssetsWaitForFailedSwap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _, _ := newInstallHost(t)
		st := &disconnectStore{memPlatformStore: newMemPlatformStore(), rejectVersion: "2.0.0"}
		m.cfg.Store = st
		ctx := t.Context()
		pkg := func(version, body string) string {
			path := filepath.Join(t.TempDir(), "ui.zip")
			writeZip(t, path, map[string]string{"plugin.json": strings.Replace(uiManifest, "1.0.0", version, 1), "index.js": "void 0", "ui/home.html": body})
			return path
		}
		opts := InstallOptions{AcceptUnverified: true, Consent: true}
		if _, err := m.InstallBundle(ctx, pkg("1.0.0", "original"), opts); err != nil {
			t.Fatal(err)
		}
		if err := m.Enable(ctx, "ui"); err != nil {
			t.Fatal(err)
		}
		handler := m.AssetHandler(nil)
		read := func() string {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", "/plugin-assets/ui/home.html", nil))
			return w.Body.String()
		}
		if got := read(); got != "original" {
			t.Fatal(got)
		}
		atCommit, release := make(chan struct{}), make(chan struct{})
		m.cfg.Audit = func(_ context.Context, action string, detail map[string]any) {
			if action == "plugin_loaded" && detail["version"] == "2.0.0" {
				close(atCommit)
				<-release
			}
		}
		path := pkg("2.0.0", "candidate")
		done := make(chan error, 1)
		go func() { _, err := m.InstallBundle(ctx, path, opts); done <- err }()
		select {
		case <-atCommit:
		case err := <-done:
			t.Fatal("failed before commit", err)
		}
		responses := make(chan string, 8)
		for range 8 {
			go func() { responses <- read() }()
		}
		synctest.Wait()
		if len(responses) != 0 {
			t.Error("served during uncommitted swap")
		}
		close(release)
		if err := <-done; err == nil || !strings.Contains(err.Error(), "metadata write failed") {
			t.Fatal(err)
		}
		for range 8 {
			if got := <-responses; got != "original" {
				t.Fatal("wrong generation", got)
			}
		}
	})
}
