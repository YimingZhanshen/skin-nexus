package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/ygg"
)

func TestProfileOrderAndJoinSelection(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := t.Context()
	uid, err := st.CreateUser(ctx, "u@example.org", "Owner", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	_, uuid, err := st.CreatePlayer(ctx, uid, "One")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.CreatePlayer(ctx, uid, "Two"); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 66)
	names[0], names[1], names[63], names[65] = "TWO", "missing", "one", "ONE"
	got, err := st.LookupProfiles(ctx, names)
	if err != nil || len(got) != 3 || got[0].Name != "Two" || got[1].UUID != uuid || got[2].Name != "One" {
		t.Fatalf("profiles: %+v %v", got, err)
	}
	now := time.Now().UTC()
	for i, ip := range []string{"::1", "127.0.0.1", "::1", "::1"} {
		j := ygg.JoinSession{UUID: uuid, ServerID: "srv", ServerIP: ip, CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
		if i == 2 {
			j.ServerID = "other"
		}
		if i == 3 {
			j.ExpiresAt = now
		}
		if err := st.SaveJoin(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	j, err := st.MatchLiveJoin(ctx, uuid, "srv", now, func(ip string) bool { return ip == "::1" })
	if err != nil || j.ID == 0 || j.ServerIP != "::1" || j.ServerID != "srv" {
		t.Fatalf("join: %+v %v", j, err)
	}
	if _, err = st.MatchLiveJoin(ctx, uuid, "srv", now, func(string) bool { return false }); !errors.Is(err, ygg.ErrSessionNotFound) {
		t.Fatal(err)
	}
}

func TestSQLiteHashLockWaitAndCancel(t *testing.T) {
	st := openSQLiteStore(t)
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- st.WithHashLock(t.Context(), "one", func(context.Context) error { close(held); <-release; return nil })
	}()
	<-held
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	err := st.WithHashLock(ctx, "one", func(context.Context) error { return errors.New("overlap") })
	other := st.WithHashLock(t.Context(), "other", func(context.Context) error { return nil })
	close(release)
	if e := <-done; e != nil || !errors.Is(err, context.DeadlineExceeded) || other != nil {
		t.Fatalf("lock: %v %v %v", e, err, other)
	}
	if _, ok := st.hashLocks.Load("one"); ok {
		t.Fatal("idle key retained")
	}
}

func TestSQLiteConcurrentReadModifyWrite(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := t.Context()
	if err := st.SetOption(ctx, "counter", "0"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			tx, err := st.db.BeginTx(ctx, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer tx.Rollback()
			var n int
			if err = tx.QueryRowContext(ctx, "SELECT v FROM options WHERE k=?", "counter").Scan(&n); err != nil {
				t.Error(err)
				return
			}
			if _, err = tx.ExecContext(ctx, "UPDATE options SET v=? WHERE k=?", fmt.Sprint(n+1), "counter"); err != nil {
				t.Error(err)
				return
			}
			if err = tx.Commit(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if v, _, err := st.GetOption(ctx, "counter"); err != nil || v != "8" {
		t.Fatalf("counter=%s %v", v, err)
	}
}

func BenchmarkProfileLookup(b *testing.B) {
	st, err := Open("sqlite", filepath.Join(b.TempDir(), "lookup.db"), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	if err = migrate.ApplySQLDirTracked(st.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		b.Fatal(err)
	}
	ctx := b.Context()
	uid, err := st.CreateUser(ctx, "test@example.org", "user", "x", 10, "")
	if err != nil {
		b.Fatal(err)
	}
	names := []string{"One", "Two", "Three", "Four", "Five"}
	for _, name := range names {
		if _, _, err := st.CreatePlayer(ctx, uid, name); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("Individual", func(b *testing.B) {
		for b.Loop() {
			for _, name := range names {
				if _, err := st.PlayerByName(ctx, name); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("Batch", func(b *testing.B) {
		for b.Loop() {
			if got, err := st.LookupProfiles(ctx, names); err != nil || len(got) != 5 {
				b.Fatalf("got %d %v", len(got), err)
			}
		}
	})
}
