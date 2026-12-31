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

	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

// The original manager has lost both the COMMIT reply and its connection
// to the decision ledger. The transaction itself can still finish.
type delayedPluginStore struct {
	*pendingConfigStore
	written *store.PluginSecret
}

func (s *delayedPluginStore) InstallTxState(ctx context.Context, id string) (string, error) {
	if s.offline {
		return "", errors.New("ledger offline")
	}
	return s.pluginStore.InstallTxState(ctx, id)
}

func (s *delayedPluginStore) SetPluginSecret(ctx context.Context, name, key string, ct, nonce []byte, version int) error {
	s.written = &store.PluginSecret{Ciphertext: ct, Nonce: nonce, KeyVersion: version}
	return s.pluginStore.SetPluginSecret(ctx, name, key, ct, nonce, version)
}

// Let the production job sweep time out quickly. Restore a normal wait
// for the actual discovery transaction, then signal that it can contend.
type replacementStore struct {
	pluginStore
	listing chan struct{}
}

func (s *replacementStore) ListEnabledPlugins(ctx context.Context) ([]string, error) {
	if _, err := s.st.DB().ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		return nil, err
	}
	s.st.DB().SetMaxOpenConns(4) // CheckGuard reads bypass on another connection.
	close(s.listing)
	return s.pluginStore.ListEnabledPlugins(ctx)
}

func replacementPools(t *testing.T) (*delayedPluginStore, *replacementStore) {
	t.Helper()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "replacement.db")
	open := func() *store.Mysql {
		db, err := store.Open("sqlite", dsn, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	first := open()
	if err := migrate.ApplySQLDirTracked(first.DB(), filepath.Join("..", "..", "migrations"), first.Engine()); err != nil {
		t.Fatal(err)
	}
	second := open()
	second.DB().SetMaxOpenConns(1)
	if _, err := second.DB().Exec("PRAGMA busy_timeout=10"); err != nil {
		t.Fatal(err)
	}
	writer := &delayedPluginStore{pendingConfigStore: &pendingConfigStore{
		pluginStore: pluginStore{st: first}, release: make(chan struct{}), finished: make(chan error, 1),
	}}
	t.Cleanup(func() {
		select {
		case <-writer.release:
		default:
			close(writer.release)
		}
	})
	return writer, &replacementStore{pluginStore: pluginStore{st: second}, listing: make(chan struct{})}
}

func loadDuringCommit(t *testing.T, cfg plugin.RuntimeConfig, writer *delayedPluginStore, reader *replacementStore, queued bool) *plugin.Manager {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release := sync.OnceFunc(func() { close(writer.release) })
	defer release()
	cfg.Store = reader
	if queued {
		cfg.Jobs = jobs.New(reader.st.DBX())
	}
	m := plugin.NewHost(cfg)
	t.Cleanup(func() { m.Close() })
	assertAllUnavailable(t, m)
	done := make(chan error, 1)
	go func() { done <- m.Load(cfg.Dir) }()
	select {
	case <-reader.listing:
	case err := <-done:
		t.Fatal("discovery did not reach inventory", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Ordinary WAL reads complete immediately. Wait until discovery is
	// actually waiting for the other pool, past the optional jobs sweep.
	for {
		select {
		case err := <-done:
			t.Fatal("discovery finished before COMMIT", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
		if reader.st.DB().Stats().InUse == 1 {
			break
		}
	}
	assertAllUnavailable(t, m)
	release()
	if err := <-writer.finished; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAuditDelayedEnableDiscovery(t *testing.T) {
	for _, queued := range []bool{true, false} {
		t.Run(fmt.Sprintf("jobs=%t", queued), func(t *testing.T) {
			checkDelayedEnableDiscovery(t, queued)
		})
	}
}

func checkDelayedEnableDiscovery(t *testing.T, queued bool) {
	t.Helper()
	ctx := t.Context()
	writer, reader := replacementPools(t)
	cfg := plugin.RuntimeConfig{Dir: t.TempDir(), Store: writer}
	pluginFiles(t, cfg.Dir, "policy", policyManifest, policyScript)
	m := loadPluginHost(t, cfg)
	writer.delay = true
	if err := m.Enable(ctx, "policy"); err == nil || !strings.Contains(err.Error(), "ledger offline") {
		t.Fatal("no unresolved enablement", err)
	}
	assertAllUnavailable(t, m)
	m.Close()
	if v, _, err := reader.st.GetOption(ctx, "plugin_enabled:policy"); err != nil || v == "1" {
		t.Fatal("old snapshot unavailable", err)
	}
	m = loadDuringCommit(t, cfg, writer, reader, queued)
	if v, ok, err := reader.st.GetOption(ctx, "plugin_enabled:policy"); err != nil || !ok || v != "1" {
		t.Fatal("enablement lost", err)
	}
	meta, err := reader.st.GetPluginMeta(ctx, "policy")
	if err != nil || meta.State != "enabled" || !bytes.Contains(meta.Manifest, []byte(`"auth.join.check":true`)) ||
		!bytes.Contains(meta.Manifest, []byte(`"auth.login.check":true`)) || m.GuardsBypassed(ctx) {
		t.Fatal("inconsistent durable guard policy", err)
	}
	if list := m.List(); len(list) != 1 || !list[0].Enabled || list[0].State != "loaded" {
		t.Fatal(list)
	}
	assertPolicy(t, m, "plugin.guard_denied")
}

func TestAuditFreshHostWithJobs(t *testing.T) {
	for _, queued := range []bool{true, false} {
		for _, mode := range []string{"rotation", "deletion"} {
			t.Run(fmt.Sprintf("%s/jobs=%t", mode, queued), func(t *testing.T) {
				ctx := t.Context()
				writer, reader := replacementPools(t)
				box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "key"))
				if err != nil {
					t.Fatal(err)
				}
				cfg := plugin.RuntimeConfig{Dir: t.TempDir(), Store: writer, SecretBox: box}
				original, updated := rand.Text(), rand.Text()
				if mode == "deletion" {
					updated = ""
				}
				meta := store.PluginMeta{Name: "repair", Version: "1.0.0", Manifest: []byte(repairManifest),
					Config: fmt.Appendf(nil, `{"label":"old","token":%q}`, original)}
				if err := writer.st.UpsertPluginMeta(ctx, meta); err != nil {
					t.Fatal(err)
				}
				if err := writer.st.SetOption(ctx, "plugin_enabled:repair", "1"); err != nil {
					t.Fatal(err)
				}
				pluginFiles(t, cfg.Dir, "repair", repairManifest, `throw Error("require repair")`)
				m := loadPluginHost(t, cfg)
				writer.delay = true
				if _, err := m.SavePluginConfig(ctx, "repair", map[string]any{"label": "saved", "token": updated}); err == nil || !strings.Contains(err.Error(), "reconciliation offline") {
					t.Fatal("no pending write", err)
				}
				m.Close()
				if raw, err := reader.st.GetPluginConfig(ctx, "repair"); err != nil || !bytes.Equal(raw, meta.Config) {
					t.Fatal("old snapshot unavailable", err)
				}
				pluginFiles(t, cfg.Dir, "repair", repairManifest, "void 0")
				m = loadDuringCommit(t, cfg, writer, reader, queued)
				view, err := m.PluginConfig("repair")
				if err != nil || !m.List()[0].Enabled || view.Values["label"] != "saved" || (view.Values["token"] == "********") != (updated != "") {
					t.Fatal("stale form or runtime", err)
				}
				raw, err := reader.st.GetPluginConfig(ctx, "repair")
				if err != nil || bytes.Contains(raw, []byte("token")) || !bytes.Contains(raw, []byte(`"label":"saved"`)) {
					t.Fatal("reverted public config", err)
				}
				s, err := reader.st.GetPluginSecret(ctx, "repair", "token")
				if updated == "" {
					if !errors.Is(err, store.ErrNotFound) {
						t.Fatal("credential restored", err)
					}
					return
				}
				want := writer.written
				if err != nil || want == nil || !bytes.Equal(want.Ciphertext, s.Ciphertext) || !bytes.Equal(want.Nonce, s.Nonce) || want.KeyVersion != s.KeyVersion {
					t.Fatal("committed ciphertext changed", err)
				}
				if got, err := box.OpenString(s.Ciphertext, s.Nonce); err != nil || got != updated {
					t.Fatal("rotation reverted", err)
				}
			})
		}
	}
}

type inconsistentInventory struct{ pluginStore }

func (s inconsistentInventory) ListEnabledPlugins(context.Context) ([]string, error) {
	return nil, nil
}

func TestDiscoveryRejectsInconsistentEnablement(t *testing.T) {
	cfg, db, m := activePolicy(t)
	m.Close()
	cfg.Store = inconsistentInventory{pluginStore{st: db}}
	m = plugin.NewHost(cfg)
	defer m.Close()
	if err := m.Load(cfg.Dir); err == nil {
		t.Fatal("accepted contradictory enablement")
	}
	assertAllUnavailable(t, m)
	meta, err := db.GetPluginMeta(t.Context(), "policy")
	if err != nil || meta.State != "enabled" {
		t.Fatal("overwrote active metadata", err)
	}
}
