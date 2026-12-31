package plugin

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

func TestInstallChangesRespectOwnerAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := putPlugin(t, "cdn", cdnManifest, cdnScript)
		m := newTestHost(t, root)
		if err := m.Load(root); err != nil {
			t.Fatal(err)
		}
		z := makeUnsignedBundle(t, t.TempDir(), "cdn", "2.0.0")
		changes := map[string]func(context.Context) error{
			"install": func(ctx context.Context) error {
				_, err := m.InstallBundle(ctx, z, InstallOptions{AcceptUnverified: true})
				return err
			},
			"rollback":  func(ctx context.Context) error { return m.Rollback(ctx, "cdn") },
			"uninstall": func(ctx context.Context) error { return m.Uninstall(ctx, "cdn", false) },
		}
		finish, err := m.beginChange(t.Context(), "cdn")
		if err != nil {
			t.Fatal(err)
		}
		for op, change := range changes {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- change(ctx) }()
			synctest.Wait()
			if len(done) != 0 {
				t.Errorf("%s bypassed change owner", op)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("%s returned %v", op, err)
			}
		}
		finish()
		if st := m.statusOf("cdn"); st == nil || st.Version != "1.0.0" {
			t.Fatal("cancelled change affected installed plugin")
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		for op, change := range changes {
			if err := change(t.Context()); !errors.Is(err, context.Canceled) {
				t.Errorf("%s after Close returned %v", op, err)
			}
		}
		if err := m.Load(root); !errors.Is(err, context.Canceled) {
			t.Errorf("Load after Close returned %v", err)
		}
	})
}

func TestCloseWaitsForActivatingBundle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := putPlugin(t, "cdn", cdnManifest, cdnScript)
		started, release := make(chan struct{}), make(chan struct{})
		m := NewHost(RuntimeConfig{Dir: root, State: newMemState(), Audit: func(_ context.Context, action string, details map[string]any) {
			if action == "plugin_loaded" && details["version"] == "2.0.0" {
				close(started)
				<-release
			}
		}})
		defer m.Close()
		if err := m.Load(root); err != nil {
			t.Fatal(err)
		}
		if err := m.Enable(t.Context(), "cdn"); err != nil {
			t.Fatal(err)
		}
		z := makeUnsignedBundle(t, t.TempDir(), "cdn", "2.0.0")
		installed := make(chan error, 1)
		go func() {
			_, err := m.InstallBundle(t.Context(), z, InstallOptions{AcceptUnverified: true})
			installed <- err
		}()
		select {
		case <-started:
		case err := <-installed:
			t.Fatalf("activation did not reach audit callback: %v", err)
		}
		closed := make(chan error, 1)
		go func() { closed <- m.Close() }()
		<-m.ctx.Done()
		synctest.Wait()
		if len(closed) != 0 {
			t.Error("Close returned during activation")
		}
		close(release)
		if err := <-installed; err != nil {
			t.Fatal(err)
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		inst := m.instances["cdn"]
		if inst == nil || inst.rt != nil || inst.jobRt != nil || len(m.changing) != 0 {
			t.Fatal("VM or change survived Close")
		}
	})
}

func TestUpgradeRollbackAndUninstallRetireBothVMs(t *testing.T) {
	root := putPlugin(t, "probe", probeManifest, probeScript)
	writePlugin(t, root, "cdn", cdnManifest, cdnScript)
	m := newJobHost(t, root, jobStore(t))
	if err := m.Enable(t.Context(), "cdn"); err != nil {
		t.Fatal(err)
	}
	other := m.instances["cdn"].rt
	bundle := filepath.Join(t.TempDir(), "probe.zip")
	install := func(script string) error {
		writeZip(t, bundle, map[string]string{
			"plugin.json": strings.Replace(probeManifest, "1.0.0", "2.0.0", 1),
			"index.js":    script,
		})
		_, err := m.InstallBundle(t.Context(), bundle, InstallOptions{AcceptUnverified: true, Consent: true})
		return err
	}
	change := func(op, version string, f func() error, wantFailure bool) {
		t.Helper()
		inst := m.instances["probe"]
		rt, job := inst.rt, inst.jobRt
		if rt == nil || job == nil || rt.vm == nil || job.vm == nil {
			t.Fatalf("%s missing live VMs", op)
		}
		if err := f(); (err != nil) != wantFailure {
			t.Fatalf("%s returned %v", op, err)
		}
		if rt.vm != nil || job.vm != nil {
			t.Fatalf("%s left a VM alive", op)
		}
		if other != m.instances["cdn"].rt || other.vm == nil {
			t.Fatalf("%s restarted unrelated plugin", op)
		}
		st := m.statusOf("probe")
		if version == "" {
			if st != nil {
				t.Fatalf("%s left plugin registered", op)
			}
		} else if st == nil || st.Version != version || !st.Enabled {
			t.Fatalf("%s left wrong active version: %+v", op, st)
		}
	}
	change("bad upgrade", "1.0.0", func() error { return install(`throw new Error("broken")`) }, true)
	change("upgrade", "2.0.0", func() error { return install(probeScript) }, false)
	change("rollback", "1.0.0", func() error { return m.Rollback(t.Context(), "probe") }, false)
	change("uninstall", "", func() error { return m.Uninstall(t.Context(), "probe", false) }, false)
}

func TestRemoveInstanceClosesBothLiveVMs(t *testing.T) {
	root := putPlugin(t, "probe", probeManifest, probeScript)
	m := newJobHost(t, root, jobStore(t))
	inst := m.instances["probe"]
	rt, job := inst.rt, inst.jobRt
	m.removeInstance("probe")
	if rt.vm != nil || job.vm != nil || inst.rt != nil || inst.jobRt != nil || m.statusOf("probe") != nil {
		t.Fatal("removed plugin retained a runtime")
	}
}
