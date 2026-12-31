package webapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/pagecache"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/union"
)

func TestUnionAndAccessLogJoinBeforeSQLClose(t *testing.T) {
	db, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()
	out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var reads pagecache.Reads
	defer reads.Shutdown()
	cache := unionServerCache{reads: &reads}
	sink, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	written := make(chan error, 1)
	logger := accesslog.New(func(ctx context.Context, e accesslog.Entry) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second || ctx.Err() != nil {
			t.Error("unbounded or cancelled sink", deadline, ctx.Err())
		}
		close(sink)
		<-release
		err := db.InsertAccessLog(ctx, e)
		written <- err
		return err
	})
	out.SetAccess(logger)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	caller := make(chan error, 1)
	go func() { _, err := cache.get(ctx, out); caller <- err }()
	select {
	case <-entered:
	case err := <-caller:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("missing fetch")
	}
	cancel()
	if err := <-caller; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		reads.Shutdown()
		logger.Shutdown()
		closed <- db.Close()
	}()
	select {
	case <-sink:
	case <-time.After(3 * time.Second):
		t.Fatal("shared HTTP request survived shutdown")
	}
	select {
	case err := <-closed:
		t.Fatal("SQL closed under sink", err)
	default:
	}
	if err := db.DB().PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err := cache.get(t.Context(), out); !errors.Is(err, context.Canceled) {
		t.Fatal("late callback admitted", err)
	}
	logger.Log(t.Context(), accesslog.Entry{Kind: accesslog.UnionOut, Outcome: accesslog.OutcomeOK})
}
