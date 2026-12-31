package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func TestFailedPluginStartupKeepsStoredConfig(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "cfg")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"cfg","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["config"],"config":{"schema":{"type":"object","properties":{"n":{"type":"integer","minimum":2}}}}}`
	for name, data := range map[string]string{"plugin.json": manifest, "index.js": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{`{"n":1}`, `{"n":`, `null`, `{"n":2} invalid`} {
		if err := db.UpsertPluginMeta(ctx, store.PluginMeta{Name: "cfg", Version: "1.0.0", Config: []byte(raw)}); err != nil {
			t.Fatal(err)
		}
		m := plugin.NewHost(plugin.RuntimeConfig{Dir: root, Store: pluginStore{st: db}})
		if err := m.Load(root); err != nil {
			t.Fatal(err)
		}
		if err := m.Enable(ctx, "cfg"); err == nil {
			t.Fatal("accepted invalid config")
		}
		m.Close()
		rec, err := db.GetPluginMeta(ctx, "cfg")
		if err != nil || string(rec.Config) != raw || rec.State != "error" || rec.LastError == "" {
			t.Fatalf("stored config after load: %+v, %v", rec, err)
		}
	}
}

func TestForcedDrainJoinsHTTPQueuesAndPlugins(t *testing.T) {
	grace, cancel := context.WithCancel(t.Context())
	defer cancel()
	host := plugin.NewHost(plugin.RuntimeConfig{})
	q := jobs.NewBackground(1, 0)
	started, finished, workerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if !q.TryGo(func(ctx context.Context) { <-ctx.Done(); close(workerDone) }) {
		t.Fatal("queue rejected task")
	}
	server := newHTTPServer("", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		<-workerDone
		close(finished)
	}))
	test := httptest.NewUnstartedServer(server.Handler)
	test.Config = server
	test.Start()
	defer test.Close()
	client := make(chan struct{})
	go func() {
		defer close(client)
		if resp, err := test.Client().Get(test.URL); err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	cancel()
	done := make(chan error, 1)
	go func() {
		done <- q.DrainAfter(grace, func() error {
			return drainAndStop(grace, server, func() {
				_ = host.Shutdown(grace)
			})
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown stuck waiting on handler or worker")
	}
	select {
	case <-finished:
	default:
		t.Fatal("returned before handler exit")
	}
	if q.TryGo(func(context.Context) {}) || !errors.Is(host.Load(t.TempDir()), context.Canceled) {
		t.Fatal("work admitted after shutdown")
	}
	<-client
}
