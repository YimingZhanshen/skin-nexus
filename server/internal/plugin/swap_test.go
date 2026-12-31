package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type interruptedStore struct {
	*memPlatformStore
	interrupt bool
}

func (s *interruptedStore) WithPluginActivation(ctx context.Context, fn func(context.Context) error) error {
	err := s.memPlatformStore.WithPluginActivation(ctx, fn)
	if err == nil && s.interrupt {
		panic("interrupted")
	}
	return err
}

func TestInterruptedPluginSwap(t *testing.T) {
	for _, op := range []string{"upgrade", "rollback"} {
		for _, phase := range []string{"beforeCommit", "afterCommit"} {
			t.Run(op+"/"+phase, func(t *testing.T) {
				m, ring, priv, root := newInstallHost(t)
				st := &interruptedStore{memPlatformStore: newMemPlatformStore()}
				m.cfg.Store = st
				ctx := t.Context()
				dir := t.TempDir()
				first := makeSignedBundle(t, dir, "demo", "1.0.0", ring, priv, "test")
				second := makeUnsignedBundle(t, dir, "demo", "1.0.0")
				install := func(path string) string {
					res, err := m.InstallBundle(ctx, path, InstallOptions{Source: "upload", AcceptUnverified: true})
					if err != nil {
						t.Fatal(err)
					}
					return res.Inspection.ZipSHA
				}
				signed := install(first)
				if err := m.Enable(ctx, "demo"); err != nil {
					t.Fatal(err)
				}
				inspection, err := m.InspectBundle(second)
				if err != nil {
					t.Fatal(err)
				}
				if op == "rollback" {
					install(second)
				}
				// Abort after the directory renames, on either side of SQL commit.
				st.interrupt = phase == "afterCommit"
				m.cfg.Audit = func(_ context.Context, action string, _ map[string]any) {
					if !st.interrupt && action == "plugin_loaded" {
						panic("interrupted")
					}
				}
				func() {
					defer func() {
						if recover() != "interrupted" {
							t.Fatal("swap did not reach interruption")
						}
					}()
					if op == "rollback" {
						if err := m.Rollback(ctx, "demo"); err != nil {
							t.Fatal(err)
						}
					} else {
						install(second)
					}
				}()
				m.Close()
				st.interrupt = false
				cfg := m.cfg
				cfg.Audit = nil
				m = NewHost(cfg)
				defer m.Close()
				if err := m.Load(root); err != nil {
					t.Fatal(err)
				}
				status := m.statusOf("demo")
				if status == nil || !status.Enabled || status.Version != "1.0.0" {
					t.Fatalf("missing service: %+v", status)
				}
				if (op == "upgrade") == (phase == "beforeCommit") {
					if status.Trust != TrustVerified || status.Signer != "test" || status.Digest != signed {
						t.Fatalf("lost signed origin: %+v", status)
					}
				} else if status.Trust != TrustUnsigned || status.Signer != "" || status.Digest != inspection.ZipSHA {
					t.Fatalf("inherited signer: %+v", status)
				}
				if _, err := os.Stat(m.swapPath("pending", "demo")); !os.IsNotExist(err) {
					t.Fatal("journal not retired", err)
				}
			})
		}
	}
}

func TestSameVersionModifiedBundleRejected(t *testing.T) {
	m, ring, priv, root := newInstallHost(t)
	ctx := t.Context()
	if _, err := m.InstallBundle(ctx, makeSignedBundle(t, t.TempDir(), "demo", "1.0.0", ring, priv, "test"), InstallOptions{Source: "market"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if err := os.WriteFile(filepath.Join(root, "demo", "index.js"), []byte("skin.log('changed')"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		m = NewHost(m.cfg)
		if err := m.Load(root); err != nil {
			t.Fatal(err)
		}
		status := m.statusOf("demo")
		if status.State != "error" || status.Trust != "" || m.PluginSigner("demo") != "" || m.instances["demo"].rt != nil {
			t.Fatalf("modified bytes trusted: %+v", status)
		}
		if err := m.Enable(ctx, "demo"); err == nil {
			t.Fatal("enabled modified bundle")
		}
		m.Close()
	}
}

func TestPendingReinstallBetweenRenames(t *testing.T) {
	m, ring, priv, root := newInstallHost(t)
	ctx := t.Context()
	if _, err := m.InstallBundle(ctx, makeSignedBundle(t, t.TempDir(), "demo", "1.0.0", ring, priv, "test"), InstallOptions{Source: "market"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	previous, err := m.currentOrigin(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	j := swapIntent{Incoming: previous, Previous: &previous, ID: txID()}
	if err := writeRecord(m.swapPath("pending", "demo"), j); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "demo"), m.outgoingPath(j)); err != nil {
		t.Fatal(err)
	}
	m = NewHost(m.cfg)
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if got := m.statusOf("demo"); got == nil || !got.Enabled || got.Signer != "test" || got.Digest != previous.Checksum {
		t.Fatalf("lost old directory: %+v", got)
	}
}

func TestRollbackRejectsModifiedBackup(t *testing.T) {
	m, ring, priv, _ := newInstallHost(t)
	ctx := t.Context()
	if _, err := m.InstallBundle(ctx, makeSignedBundle(t, t.TempDir(), "demo", "1.0.0", ring, priv, "test"), InstallOptions{Source: "market"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallBundle(ctx, makeUnsignedBundle(t, t.TempDir(), "demo", "1.0.0"), InstallOptions{Source: "upload", AcceptUnverified: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.stateDir(), "rollback", "demo", "index.js"), []byte("skin.log('modified')"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(ctx, "demo"); err != ErrDigestMismatch {
		t.Fatalf("rollback accepted modified backup: %v", err)
	}
	if status := m.statusOf("demo"); !status.Enabled || status.Trust != TrustUnsigned || status.Signer != "" {
		t.Fatalf("replaced live plugin: %+v", status)
	}
	if err := os.Remove(m.swapPath("rollback", "demo")); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(ctx, "demo"); err != ErrDigestMismatch {
		t.Fatalf("rollback without a receipt: %v", err)
	}
}

func TestManagedRepairNeverRunsUnverifiedCopy(t *testing.T) {
	for _, damage := range []string{"missing receipt", "modified files"} {
		t.Run(damage, func(t *testing.T) {
			m, ring, priv, root := newInstallHost(t)
			ctx := t.Context()
			dir := t.TempDir()
			path := makeSignedBundle(t, dir, "demo", "1.0.0", ring, priv, "test")
			opts := InstallOptions{Source: "market"}
			res, err := m.InstallBundle(ctx, path, opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(ctx, "demo"); err != nil {
				t.Fatal(err)
			}
			m.Close()
			if damage == "missing receipt" {
				err = os.Remove(m.swapPath("origins", "demo"))
			} else {
				err = os.WriteFile(filepath.Join(root, "demo", "index.js"), []byte("skin.log('modified')"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			m = NewHost(m.cfg)
			defer m.Close()
			if err := m.Load(root); err != nil {
				t.Fatal(err)
			}
			checkBlocked := func() {
				t.Helper()
				if st := m.statusOf("demo"); st == nil || st.Enabled || st.Trust != "" || m.instances["demo"].rt != nil {
					t.Fatalf("unverified copy activated: %+v", st)
				}
				rec, ok, err := m.platformStore().GetPluginMeta(ctx, "demo")
				if err != nil || !ok || rec.Checksum != res.Inspection.ZipSHA {
					t.Fatalf("lost managed provenance: %+v %v", rec, err)
				}
			}
			checkBlocked()
			bad := makeUnsignedBundle(t, dir, "demo", "2.0.0")
			rewriteZipEntry(t, bad, "index.js", "throw new Error('failed repair')")
			if _, err := m.InstallBundle(ctx, bad, InstallOptions{AcceptUnverified: true}); err == nil {
				t.Fatal("expected activation failure")
			}
			checkBlocked()
			if _, err := m.InstallBundle(ctx, path, opts); err != nil {
				t.Fatal(err)
			}
			if err := m.Rollback(ctx, "demo"); err != ErrDigestMismatch {
				t.Fatalf("rollback into unverified copy: %v", err)
			}
			if st := m.statusOf("demo"); !st.Enabled || st.Digest != res.Inspection.ZipSHA || st.Trust != TrustVerified {
				t.Fatalf("repair failed: %+v", st)
			}
		})
	}
}
