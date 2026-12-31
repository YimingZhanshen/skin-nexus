package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

type lostCommitStore struct {
	pluginStore
	afterCommit func()
	loseReply   bool
	unavailable bool
}

func (s *lostCommitStore) WithPluginActivation(ctx context.Context, fn func(context.Context) error) error {
	if err := s.pluginStore.WithPluginActivation(ctx, fn); err != nil {
		return err
	}
	if fn := s.afterCommit; fn != nil {
		s.afterCommit = nil
		fn()
		if s.loseReply {
			return errors.New("lost commit acknowledgement")
		}
	}
	return nil
}

func (s *lostCommitStore) InstallTxState(ctx context.Context, id string) (string, error) {
	if s.unavailable {
		return "", errors.New("ledger unavailable")
	}
	return s.pluginStore.InstallTxState(ctx, id)
}

func activationBundle(t *testing.T, manifest, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range map[string]string{"plugin.json": manifest, "index.js": script} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPluginCommitRecovery(t *testing.T) {
	for _, phase := range []string{"lost reply", "pending cleanup", "unavailable ledger", "missing committed tree", "entrypoint rejected", "public rollback"} {
		t.Run(phase, func(t *testing.T) {
			db, err := store.Open("sqlite", ":memory:", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			st := &lostCommitStore{pluginStore: pluginStore{st: db}}
			root := t.TempDir()
			start := func() *plugin.Manager {
				m := plugin.NewHost(plugin.RuntimeConfig{Dir: root, Store: st})
				if err := m.Load(root); err != nil {
					m.Close()
					t.Fatal(err)
				}
				return m
			}
			m := start()
			defer func() { m.Close() }()
			const v1 = `{"name":"sample","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config","store:docs","store:kv"],"store":{"schemaVersion":1,"collections":{"rows":{}}},"config":{"schema":{"type":"object","required":["title"],"properties":{"title":{"type":"string"}}}}}`
			if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "sample", Version: "1.0.0", Manifest: []byte(v1), Config: []byte(`{"title":"original"}`)}); err != nil {
				t.Fatal(err)
			}
			opts := plugin.InstallOptions{AcceptUnverified: true, Consent: true}
			if _, err := m.InstallBytes(ctx, activationBundle(t, v1, "void 0"), opts); err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(ctx, "sample"); err != nil {
				t.Fatal(err)
			}
			v2 := `{"name":"sample","version":"2.0.0","hookApi":2,"entrypoint":"index.js","permissions":["store:docs","store:kv"],"store":{"schemaVersion":2,"collections":{"rows":{}}}}`
			script := `skin.store.kv.set("candidate","written");skin.store.collection("rows").put("entry",{version:2});`
			origins := filepath.Join(root, ".state", "origins")
			displaced := origins + "-saved"
			pending := filepath.Join(root, ".state", "pending", "sample.json")
			unresolved := phase == "unavailable ledger" || phase == "missing committed tree"
			st.loseReply = phase == "lost reply" || unresolved
			switch phase {
			case "lost reply":
				st.afterCommit = func() {}
			case "unavailable ledger", "missing committed tree":
				st.afterCommit = func() { st.unavailable = true }
			case "pending cleanup":
				st.afterCommit = func() {
					if err := os.Rename(origins, displaced); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(origins, []byte("occupied"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "entrypoint rejected":
				script += `throw new Error("reject candidate")`
			case "public rollback":
				v2 = strings.Replace(v2, `"schemaVersion":2`, `"schemaVersion":1`, 1)
			}
			res, err := m.InstallBytes(ctx, activationBundle(t, v2, script), opts)
			if phase == "entrypoint rejected" || unresolved {
				if err == nil {
					t.Fatal("expected activation error")
				}
			} else if err != nil || res.State != "loaded" {
				t.Fatal(res, err)
			}
			if phase == "pending cleanup" || unresolved {
				if _, err := os.Stat(pending); err != nil {
					t.Fatal("lost pending decision", err)
				}
				if phase == "pending cleanup" {
					if status := m.List()[0]; status.Health != "degraded" || !strings.Contains(status.LastError, "cleanup pending") {
						t.Fatal("missing cleanup warning", status)
					}
					if err := os.Remove(origins); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(displaced, origins); err != nil {
						t.Fatal(err)
					}
				}
			}
			if unresolved {
				if list := m.List(); len(list) != 1 || list[0].Enabled || list[0].State != "error" {
					t.Fatal("published an uncertain generation", list)
				}
				st.unavailable = false
			} else if phase != "entrypoint rejected" {
				if list := m.List(); len(list) != 1 || !list[0].Enabled || list[0].Version != "2.0.0" {
					t.Fatal("committed runtime lost", list)
				}
			}
			var state string
			if err := db.DB().QueryRowContext(ctx, "SELECT state FROM plugin_install_tx WHERE to_version='2.0.0'").Scan(&state); err != nil {
				t.Fatal(err)
			}
			if phase == "entrypoint rejected" && state != "failed" || phase != "entrypoint rejected" && state != "loaded" {
				t.Fatal("false decision", state)
			}
			m.Close()
			if phase == "missing committed tree" {
				live := filepath.Join(root, "sample")
				saved := filepath.Join(root, ".state", "saved")
				if err := os.Rename(live, saved); err != nil {
					t.Fatal(err)
				}
				m = start()
				if list := m.List(); len(list) != 1 || list[0].State != "error" || list[0].Enabled {
					t.Fatal("lost committed tree went unnoticed", list)
				}
				if _, err := os.Stat(pending); err != nil {
					t.Fatal("discarded the decision", err)
				}
				if _, err := os.Stat(live); !os.IsNotExist(err) {
					t.Fatal("restored old code against migrated data", err)
				}
				m.Close()
				if err := os.Rename(saved, live); err != nil {
					t.Fatal(err)
				}
			}
			m = start()
			if _, err := os.Stat(pending); !os.IsNotExist(err) {
				t.Fatal("cleanup not completed", err)
			}
			if phase == "public rollback" {
				if err := m.Rollback(ctx, "sample"); err != nil {
					t.Fatal(err)
				}
				m.Close()
				m = start()
			}
			version, schema := "2.0.0", 2
			if phase == "public rollback" || phase == "entrypoint rejected" {
				version, schema = "1.0.0", 1
				if view, err := m.PluginConfig("sample"); err != nil || view.Values["title"] != "original" {
					t.Fatal("public settings lost", view, err)
				}
			}
			if list := m.List(); len(list) != 1 || !list[0].Enabled || list[0].Version != version {
				t.Fatal("restart mismatch", list)
			}
			if latest, err := db.PluginMigrationLatest(ctx, "sample"); err != nil || latest != schema {
				t.Fatal(latest, err)
			}
			if got, _, ok, err := db.GetPluginKV(ctx, "sample", "", "candidate"); err != nil || ok != (phase != "entrypoint rejected") || ok && got != "written" {
				t.Fatal(got, ok, err)
			}
			if n, err := db.CountPluginDocs(ctx, "sample", "rows"); err != nil || (n == 0) != (phase == "entrypoint rejected") {
				t.Fatal(n, err)
			}
		})
	}
}
