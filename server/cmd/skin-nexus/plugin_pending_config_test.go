package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

// Return the write error while SQLite still holds the WAL writer slot.
// A reader outside BEGIN IMMEDIATE would see the old plaintext and label.
type pendingConfigStore struct {
	pluginStore
	delay, offline bool
	release        chan struct{}
	finished       chan error
	retry          chan struct{}
}

// The next generation must not inspect metadata until its locking read.
func (s *pendingConfigStore) GetPluginMeta(ctx context.Context, name string) (plugin.PluginMetaRecord, bool, error) {
	if s.retry != nil {
		return plugin.PluginMetaRecord{}, false, errors.New("metadata read before reconciliation")
	}
	return s.pluginStore.GetPluginMeta(ctx, name)
}

func (s *pendingConfigStore) WithPluginActivation(ctx context.Context, fn func(context.Context) error) error {
	if s.offline {
		return errors.New("immediate reconciliation offline")
	}
	if !s.delay {
		if s.retry != nil {
			close(s.retry)
			s.retry = nil
		}
		return s.pluginStore.WithPluginActivation(ctx, fn)
	}
	s.delay = false
	ready := make(chan error, 1)
	go func() {
		s.finished <- s.pluginStore.WithPluginActivation(context.WithoutCancel(ctx), func(tx context.Context) error {
			err := fn(tx)
			ready <- err
			<-s.release
			return err
		})
	}()
	select {
	case err := <-ready:
		if err != nil {
			return err
		}
	case err := <-s.finished:
		s.finished <- err
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	s.offline = true
	return errors.New("lost acknowledgement")
}

func TestGatePendingConfigCommit(t *testing.T) {
	for _, op := range []string{"reload", "enable", "discovery", "managed", "rediscovery-import"} {
		modes := []string{"rotation", "deletion"}
		if op == "rediscovery-import" {
			modes = []string{"automatic"}
		}
		for _, mode := range modes {
			t.Run(op+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				db, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "pending.db"), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if err = migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), db.Engine()); err != nil {
					t.Fatal(err)
				}
				st := &pendingConfigStore{pluginStore: pluginStore{st: db}, release: make(chan struct{}), finished: make(chan error, 1)}
				box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
				if err != nil {
					t.Fatal(err)
				}
				cfg := plugin.RuntimeConfig{Dir: t.TempDir(), Store: st, SecretBox: box}
				original, updated := rand.Text(), rand.Text()
				if mode == "deletion" {
					updated = ""
				}
				meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(repairManifest), Config: fmt.Appendf(nil, `{"token":%q,"label":"old"}`, original)}
				if err := db.UpsertPluginMeta(ctx, meta); err != nil {
					t.Fatal(err)
				}
				if err := db.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
					t.Fatal(err)
				}
				pluginFiles(t, cfg.Dir, "repair", repairManifest, `throw Error("fail entrypoint")`)
				m := loadPluginHost(t, cfg)
				defer m.Close()
				if !strings.Contains(m.List()[0].LastError, "fail entrypoint") {
					t.Fatal(m.List())
				}
				release := sync.OnceFunc(func() { close(st.release) })
				defer release()
				label := "changed"
				st.delay = true
				if mode == "automatic" {
					// An import triggered by a schema change loses its reply.
					// Discovery replaces the old instance with an error entry.
					label, updated = "old", original
					next := strings.Replace(repairManifest, `"token":{"format":"secret"},`, "", 1)
					pluginFiles(t, cfg.Dir, "repair", next, "void 0")
					err = m.Load(cfg.Dir)
				} else {
					_, err = m.SavePluginConfig(ctx, "repair", map[string]any{"label": label, "token": updated})
				}
				if err == nil || !st.offline || !strings.Contains(err.Error(), "reconciliation offline") {
					t.Fatal(err)
				}
				if _, err := m.PluginConfig("repair"); err == nil {
					t.Fatal("served uncertain configuration")
				}
				raw, err := db.GetPluginConfig(ctx, "repair")
				if err != nil || !bytes.Equal(raw, meta.Config) {
					t.Fatal("not observing prior WAL snapshot", err)
				}
				pluginFiles(t, cfg.Dir, "repair", repairManifest, "void 0")
				retry := make(chan struct{})
				st.offline, st.retry = false, retry
				done := make(chan error, 1)
				bundle := activationBundle(t, strings.Replace(repairManifest, "1.0.0", "2.0.0", 1), "void 0")
				go func() {
					switch op {
					case "reload", "rediscovery-import":
						done <- m.Reload(ctx, "repair")
					case "enable":
						done <- m.Enable(ctx, "repair")
					case "discovery":
						done <- m.Load(cfg.Dir)
					case "managed":
						_, err := m.InstallBytes(ctx, bundle, plugin.InstallOptions{AcceptUnverified: true, Consent: true})
						done <- err
					}
				}()
				select {
				case <-retry:
				case err := <-done:
					t.Fatal("missed transactional read", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				for db.DB().Stats().InUse < 2 {
					select {
					case err := <-done:
						t.Fatal("skipped writer lock", err)
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(time.Millisecond):
					}
				}
				release()
				if err := <-st.finished; err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				view, err := m.PluginConfig("repair")
				if err != nil || view.Values["label"] != label || (view.Values["token"] == "********") != (updated != "") {
					t.Fatal("stale active configuration", err)
				}
				raw, err = db.GetPluginConfig(ctx, "repair")
				if err != nil || bytes.Contains(raw, []byte(original)) || !bytes.Contains(raw, []byte(`"label":"`+label+`"`)) {
					t.Fatal("stale durable configuration", err)
				}
				v, err := db.GetPluginSecret(ctx, "repair", "token")
				if updated == "" {
					if !errors.Is(err, store.ErrNotFound) {
						t.Fatal("deleted credential restored", err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if got, err := box.OpenString(v.Ciphertext, v.Nonce); err != nil || got != updated {
						t.Fatal("rotation reverted", err)
					}
				}
			})
		}
	}
}
