package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"skin-nexus/server/internal/pagecache"
)

func TestSQLCloseJoinsSharedReads(t *testing.T) {
	s := openSQLiteStore(t)
	c := pagecache.Cache[int]{Reads: pagecache.ReadsFor(s)}
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	waiting, closed := make(chan error, 1), make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		_, err := c.Get(ctx, time.Minute, func(read context.Context) (int, error) {
			close(started)
			<-read.Done()
			close(cancelled)
			<-release
			return 0, read.Err()
		})
		waiting <- err
	}()
	<-started
	cancel()
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	c.Invalidate() // the pending read is no longer reachable from c
	go func() { closed <- s.Close() }()
	select {
	case <-cancelled:
		if err := s.DB().PingContext(t.Context()); err != nil {
			t.Error("SQL closed during fetch", err)
		}
		select {
		case <-closed:
			close(release)
			t.Fatal("Close did not join detached fetch")
		default:
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("shared context not cancelled")
	}
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(t.Context(), time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("admitted late fetch", err)
	}
	if _, _, err := s.SkinlibList(t.Context(), SkinlibOpts{CardsOnly: true, PublicOnly: true}); !errors.Is(err, context.Canceled) {
		t.Fatal("admitted late SQL query", err)
	}
}

func TestStopSharedSkinlibRead(t *testing.T) {
	s := openSQLiteStore(t)
	s.DB().SetMaxOpenConns(1)
	conn, err := s.DB().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := s.DB().Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, _, err := s.SkinlibList(t.Context(), SkinlibOpts{PublicOnly: true, CardsOnly: true})
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for s.DB().Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("singleflight did not reach SQL")
		}
		time.Sleep(time.Millisecond)
	}
	s.SharedReads().Shutdown()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("singleflight not cancelled", err)
	}
}
