package plugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// Block inside real JS before the old format write. Both migration and a
// late dispatch use the same store, so the final value proves their order.
func TestReloadDrainsOldWriter(t *testing.T) {
	for _, withdraw := range []bool{false, true} {
		t.Run(fmt.Sprintf("withdraw=%t", withdraw), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				const manifest = `{"name":"writer","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["store:docs","store:kv","http:routes"],"routes":[{"method":"GET","path":"/write","tier":"public"}],"store":{"schemaVersion":1}}`
				root := putPlugin(t, "writer", manifest, `skin.route("GET","/write",function(){skin.log("before");skin.store.kv.set("format","v1");return 1})`)
				st := newMemPlatformStore()
				m := NewHost(RuntimeConfig{Dir: root, Store: st})
				defer m.Close()
				if err := m.Load(root); err != nil {
					t.Fatal(err)
				}
				if err := m.Enable(ctx, "writer"); err != nil {
					t.Fatal(err)
				}
				old := m.instances["writer"].rt
				entered, release := make(chan struct{}), make(chan struct{})
				old.logSink = func(line string) {
					if strings.HasSuffix(line, ": before") {
						close(entered)
						<-release
						_ = m.PluginSigner("writer")
					}
				}
				call := func() int {
					w := httptest.NewRecorder()
					m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/plugins/writer/write", nil))
					return w.Code
				}
				routed := make(chan int, 1)
				go func() { routed <- call() }()
				<-entered
				writePlugin(t, root, "writer", strings.Replace(strings.Replace(manifest, "1.0.0", "2.0.0", 1), `"schemaVersion":1`, `"schemaVersion":2`, 1),
					`skin.store.onUpgrade(function(){if(skin.store.kv.get("format")!=="v1")throw new Error("missing old write");skin.store.kv.set("format","v2")})
skin.route("GET","/write",function(){return 2})`)
				request, cancel := context.WithCancel(ctx)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- m.Reload(request, "writer") }()
				synctest.Wait()
				if latest, _ := st.PluginMigrationLatest(ctx, "writer"); latest != 1 || len(done) != 0 || !old.paused.Load() {
					t.Error("did not drain before migrating", latest)
				}
				if got := call(); got != 503 {
					t.Error("admitted stale writer", got)
				}
				if withdraw {
					cancel()
					if err := <-done; !errors.Is(err, context.Canceled) || old.paused.Load() {
						t.Error("failed to withdraw", err)
					}
				}
				close(release)
				if code := <-routed; code != 200 {
					t.Fatal("old write failed", code)
				}
				want := "v2"
				if withdraw {
					want = "v1"
					old.logSink = nil
					if call() != 200 {
						t.Fatal("did not reopen old runtime")
					}
				} else {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					if old.vm != nil || call() != 200 {
						t.Fatal("wrong runtime after reload")
					}
				}
				if got, _, ok, err := st.GetPluginKV(ctx, "writer", "", "format"); err != nil || !ok || got != want {
					t.Fatal("format", got, err)
				}
			})
		})
	}
}

func TestThirdUpgradeRetainsRollbackPoint(t *testing.T) {
	for _, phase := range []string{"reject", "interrupt", "committed", "promoting"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			st := &interruptedStore{memPlatformStore: newMemPlatformStore()}
			cfg := RuntimeConfig{Dir: root, Store: st}
			m := NewHost(cfg)
			defer func() { m.Close() }()
			install := func(major int, script string) error {
				path := filepath.Join(t.TempDir(), "upgrade.zip")
				writeZip(t, path, map[string]string{"plugin.json": fmt.Sprintf(`{"name":"demo","version":"%d.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"title":{"type":"string","default":"initial"}}}}}`, major), "index.js": script})
				_, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true, Consent: true})
				return err
			}
			for _, major := range []int{1, 2} {
				if err := install(major, "void 0"); err != nil {
					t.Fatal(err)
				}
				if err := m.Enable(ctx, "demo"); err != nil {
					t.Fatal(err)
				}
				if _, err := m.SavePluginConfig(ctx, "demo", map[string]any{"title": fmt.Sprint(major)}); err != nil {
					t.Fatal(err)
				}
			}
			path := m.swapPath("rollback", "demo")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "reject" {
				if err := install(3, `throw new Error("rejected")`); err == nil || !strings.Contains(err.Error(), "rejected") {
					t.Fatal(err)
				}
			} else {
				st.interrupt = phase == "committed" || phase == "promoting"
				m.cfg.Audit = func(_ context.Context, action string, _ map[string]any) {
					if phase == "interrupt" && action == "plugin_loaded" {
						panic("interrupted")
					}
				}
				func() {
					defer func() {
						if recover() != "interrupted" {
							t.Fatal("did not reach crash boundary")
						}
					}()
					if err := install(3, "void 0"); err != nil {
						t.Fatal(err)
					}
				}()
				st.interrupt = false
			}
			m.Close()
			if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
				t.Fatal("premature receipt replacement", err)
			}
			if phase == "promoting" {
				// Crash after promotion of the directory, before its receipt.
				j, err := m.pendingIntent("demo")
				if err != nil {
					t.Fatal(err)
				}
				backup := filepath.Join(m.stateDir(), "rollback", "demo")
				if err := os.RemoveAll(backup); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(m.outgoingPath(j), backup); err != nil {
					t.Fatal(err)
				}
			}
			m = NewHost(cfg)
			if err := m.Load(root); err != nil {
				t.Fatal(err)
			}
			check := func(version, title string) {
				t.Helper()
				view, err := m.PluginConfig("demo")
				if err != nil || view.Values["title"] != title || m.statusOf("demo").Version != version || !m.statusOf("demo").Enabled {
					t.Fatal("wrong generation or settings", version, err)
				}
			}
			version, prior, title := "2.0.0", "1.0.0", "1"
			if phase == "committed" || phase == "promoting" {
				version, prior, title = "3.0.0", "2.0.0", "2"
			}
			check(version, "2")
			if err := m.Rollback(ctx, "demo"); err != nil {
				t.Fatal(err)
			}
			check(prior, title)
		})
	}
}

func TestLegacyNestedSecretPromotedAndCleared(t *testing.T) {
	ctx := t.Context()
	root := putPlugin(t, "demo", `{"name":"demo","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"group":{"type":"object","properties":{"key":{"type":"string","x-ui":"password"}}}}}}}`, "void 0")
	st := newMemPlatformStore()
	box, err := NewSecretBox("", filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	value := txID()
	if err := st.SetPluginConfig(ctx, "demo", []byte(fmt.Sprintf(`{"group":{"key":%q}}`, value))); err != nil {
		t.Fatal(err)
	}
	m := NewHost(RuntimeConfig{Dir: root, Store: st, SecretBox: box})
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if raw, _, err := st.GetPluginConfig(ctx, "demo"); err != nil || bytes.Contains(raw, []byte(value)) || len(st.secrets) != 1 {
		t.Fatal("legacy value not migrated", err)
	}
	if err := m.Enable(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	if got := m.instances["demo"].config.all()["group"].(map[string]any)["key"]; got != value {
		t.Fatal("lost legacy value")
	}
	if _, err := m.SavePluginConfig(ctx, "demo", map[string]any{"group": map[string]any{"key": ""}}); err != nil {
		t.Fatal(err)
	}
	if len(st.secrets) != 0 {
		t.Fatal("cleared value retained")
	}
	if err := m.Reload(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	if _, found := m.instances["demo"].config.all()["group"].(map[string]any)["key"]; found {
		t.Fatal("cleared value reappeared")
	}
}

func TestLegacySecretImportedBeforeReplacingFailedPlugin(t *testing.T) {
	ctx := t.Context()
	manifest := `{"name":"demo","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"label":{"type":"string"},"group":{"type":"object","properties":{"key":{"format":"secret"}}}}}}}`
	root := putPlugin(t, "demo", manifest, `throw Error("startup failed")`)
	box, err := NewSecretBox("", filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	st := newMemPlatformStore()
	if err := st.SetOption(ctx, optionKey("demo"), "1"); err != nil {
		t.Fatal(err)
	}
	value := txID()
	raw := fmt.Appendf(nil, `{"group":{"key":%q},"label":"old"}`, value)
	if err := st.UpsertPluginMeta(ctx, PluginMetaRecord{Name: "demo", Version: "1.0.0", Manifest: []byte(manifest), Config: raw}); err != nil {
		t.Fatal(err)
	}
	m := NewHost(RuntimeConfig{Dir: root, Store: st, SecretBox: box})
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if !m.instances["demo"].loadFailed {
		t.Fatal("entrypoint did not fail")
	}
	path := filepath.Join(t.TempDir(), "upgrade.zip")
	writeZip(t, path, map[string]string{"plugin.json": strings.Replace(manifest, "1.0.0", "2.0.0", 1), "index.js": "void 0"})
	if _, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true, Consent: true}); err != nil {
		t.Fatal(err)
	}
	values := m.instances["demo"].config.all()
	if values["label"] != "old" || values["group"].(map[string]any)["key"] != value {
		t.Fatal("replacement lost legacy config")
	}
	if data, err := os.ReadFile(m.swapPath("rollback", "demo")); err != nil || bytes.Contains(data, []byte(value)) {
		t.Fatal("unsafe rollback receipt", err)
	}
}
