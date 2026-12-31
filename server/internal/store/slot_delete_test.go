package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

func TestHashLockOneAcquisitionDeadline(t *testing.T) {
	// Block three seconds on another local writer, then exhaust connection slots.
	// The virtual clock checks both boundaries without a five-second wall wait.
	synctest.Test(t, func(t *testing.T) {
		s := &Mysql{hashSlots: make(chan struct{}, 1)}
		s.hashSlots <- struct{}{}
		held := make(chan struct{})
		s.hashLocks.Store("shared", held)
		time.AfterFunc(3*time.Second, func() { s.hashLocks.Delete("shared"); close(held) })
		for _, key := range []string{"shared", "held"} {
			if key == "held" {
				s.hashLocks.Store(key, make(chan struct{}))
			}
			start := time.Now()
			err := s.WithHashLock(t.Context(), key, func(context.Context) error {
				return errors.New("unexpected admission")
			})
			if !errors.Is(err, ErrBusy) || time.Since(start) != 5*time.Second {
				t.Fatalf("%s: %v after %v", key, err, time.Since(start))
			}
		}
		if _, ok := s.hashLocks.Load("shared"); ok {
			t.Fatal("leaked local lock after slot timeout")
		}
	})
}

func TestSlotAndDeleteInterleaving(t *testing.T) {
	checkSlotAndDelete(t, openSQLiteStore(t))
}

func checkSlotAndDelete(t *testing.T, s *Mysql) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	uid, err := s.CreateUser(ctx, "wear@example.org", "wearer", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser(ctx, "other@example.org", "other", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, _, err := s.CreatePlayer(ctx, uid, "Wearer")
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	checkStamp := func(want time.Time) {
		t.Helper()
		var got time.Time
		if err := s.db.QueryRowContext(ctx, "SELECT updated_at FROM players WHERE id=?", pid).Scan(&got); err != nil || !got.Equal(want) {
			t.Fatalf("updated_at=%v want %v: %v", got, want, err)
		}
	}
	for i := range 4 {
		tid, err := s.AddTexture(ctx, other, "skin", hashOf(fmt.Sprint(i)), "default", TextureMeta{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddClosetEntry(ctx, uid, tid, ""); err != nil {
			t.Fatal(err)
		}
		owner := uid
		if i >= 2 {
			owner = 0
		}
		wear := func(tx *dbx.Tx) error {
			if err := s.setSlotTx(ctx, tx, pid, owner, "skin", tid, owner != 0); err != nil {
				return err
			}
			var got time.Time
			if err := tx.QueryRowContext(ctx, "SELECT updated_at FROM players WHERE id=?", pid).Scan(&got); err != nil || !got.Equal(stamp) {
				return fmt.Errorf("wear timestamp %v: %v", got, err)
			}
			return nil
		}
		unbindStamp := stamp.Add(30 * time.Second)
		remove := func(tx *dbx.Tx) error {
			_, err := s.deleteTextureTx(ctx, tx, tid, other, other, true, "test")
			return err
		}
		// Each operation reads a distinct clock. A missing forced-clear timestamp
		// would leave the earlier wear time visible.
		deleteFirst := i%2 == 0
		first, second := wear, remove
		var want error
		if deleteFirst {
			first, second = remove, wear
			want = ErrSlotTextureMissing
		}
		s.now = func() time.Time {
			if deleteFirst {
				return unbindStamp
			}
			return stamp
		}
		interleaveTx(t, ctx, s, first, second, func() { s.now = func() time.Time { return unbindStamp } }, want)
		if p, err := s.PlayerByID(ctx, pid); err != nil || p.SkinTID != 0 {
			t.Fatalf("dangling slot: %+v %v", p, err)
		}
		var dangling int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM players WHERE tid_skin IS NOT NULL OR tid_cape IS NOT NULL").Scan(&dangling); err != nil || dangling != 0 {
			t.Fatal("raw dangling reference", dangling, err)
		}
		if !deleteFirst {
			checkStamp(unbindStamp)
		}
		stamp = stamp.Add(time.Minute)
	}
	s.now = func() time.Time { return stamp }
	tid, err := s.AddTexturePrivate(ctx, uid, "skin", hashOf("ab"), "default", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayerSlotFromCloset(ctx, pid, uid, "skin", tid); !errors.Is(err, ErrForbidden) {
		t.Fatal("own upload removed from closet", err)
	}
	if _, err := s.AddClosetEntry(ctx, uid, tid, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayerSlotFromCloset(ctx, pid, uid, "skin", tid); err != nil {
		t.Fatal(err)
	}
	checkStamp(stamp)
	if err := s.SetPlayerSlot(ctx, pid, 0, "cape", tid); !errors.Is(err, ErrSlotTypeMismatch) {
		t.Fatal("wrong type", err)
	}
	if err := s.RemoveClosetEntryByTID(ctx, uid, tid); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayerSlotFromCloset(ctx, pid, uid, "skin", tid); !errors.Is(err, ErrForbidden) {
		t.Fatal("missing closet entry", err)
	}
	stamp = stamp.Add(time.Minute)
	if err := s.SetPlayerSlotFromCloset(ctx, pid, uid, "skin", 0); err != nil {
		t.Fatal(err)
	}
	checkStamp(stamp)
	shared, err := s.AddTexture(ctx, other, "cape", hashOf("bc"), "", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddClosetEntry(ctx, uid, shared, ""); err != nil {
		t.Fatal(err)
	}
	if rows, count, err := s.WearableTextures(ctx, uid, "cape", "", 10, 0); err != nil || count != 1 || len(rows) != 1 || rows[0].ID != shared {
		t.Fatal("public item missing from picker", rows, count, err)
	}
	hidden := false
	if err := s.UpdateTextureMeta(ctx, shared, other, TextureMetaPatch{Public: &hidden}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayerSlotFromCloset(ctx, pid, uid, "cape", shared); !errors.Is(err, ErrForbidden) {
		t.Fatal("visibility change ignored", err)
	}
	if rows, count, err := s.WearableTextures(ctx, uid, "cape", "", 10, 0); err != nil || count != 0 || len(rows) != 0 {
		t.Fatal("private item in picker", rows, count, err)
	}
	if err := s.SetPlayerSlot(ctx, pid, 0, "cape", shared); err != nil {
		t.Fatal("admin curation failed", err)
	}
}

// The first operation has already performed its writes, but its real SQL
// transaction is held open until the peer starts its transaction. SQLite
// takes its writer lock at BEGIN itself, so its barrier precedes BEGIN.
func interleaveTx(t *testing.T, ctx context.Context, s *Mysql, first, second func(*dbx.Tx) error, between func(), want error) {
	t.Helper()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := first(tx); err != nil {
		t.Fatal(err)
	}
	if between != nil {
		between()
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		if s.Engine() == dialect.SQLite {
			close(ready)
		}
		peer, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			done <- err
			return
		}
		defer peer.Rollback()
		if s.Engine() != dialect.SQLite {
			close(ready)
		}
		if err := second(peer); err != nil {
			done <- err
			return
		}
		done <- peer.Commit()
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("second transaction bypassed held lock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if s.Engine() != dialect.SQLite {
		select {
		case err := <-done:
			t.Fatalf("second writer did not wait for first: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, want) {
		t.Fatalf("second transaction: got %v want %v", err, want)
	}
}

func TestReferenceDeletionOrder(t *testing.T) {
	checkReferenceDeletionOrder(t, openSQLiteStore(t))
}

func checkReferenceDeletionOrder(t *testing.T, s *Mysql) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	uid := newMeasureUser(t, s, "refs@example.com", "refs")
	other := newMeasureUser(t, s, "reader@example.com", "reader")
	for i := range 4 {
		tid, err := s.AddTexture(ctx, uid, "skin", hashOf(fmt.Sprint("ref", i)), "default", TextureMeta{})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetUserAvatar(ctx, other, tid); !errors.Is(err, ErrForbidden) {
			t.Fatal("foreign avatar", err)
		}
		write := func(tx *dbx.Tx) error {
			if i >= 2 {
				return setAvatarTx(ctx, tx, uid, tid)
			}
			_, err := addClosetTx(ctx, tx, other, tid, "")
			return err
		}
		remove := func(tx *dbx.Tx) error {
			result, err := s.deleteTextureTx(ctx, tx, tid, uid, uid, true, "test")
			if err == nil && i%2 == 1 && (i < 2 && result.Refs.Closets != 1 || i >= 2 && result.Refs.Avatars != 1) {
				return fmt.Errorf("missing committed reference: %+v", result.Refs)
			}
			return err
		}
		if i%2 == 0 {
			interleaveTx(t, ctx, s, remove, write, nil, ErrNotFound)
		} else {
			interleaveTx(t, ctx, s, write, remove, nil, nil)
		}
		if err := s.SetUserAvatar(ctx, uid, tid); !errors.Is(err, ErrNotFound) {
			t.Fatal("missing avatar texture", err)
		}
		if _, err := s.AddClosetEntry(ctx, other, tid, ""); !errors.Is(err, ErrNotFound) {
			t.Fatal("missing closet texture", err)
		}
		for _, query := range []string{"SELECT COUNT(*) FROM users WHERE avatar_tid=?", "SELECT COUNT(*) FROM user_closet WHERE texture_tid=?", "SELECT COUNT(*) FROM textures WHERE id=?"} {
			var n int
			if err := s.db.QueryRowContext(ctx, query, tid).Scan(&n); err != nil || n != 0 {
				t.Fatalf("raw references %s: %d %v", query, n, err)
			}
		}
	}
	cape, err := s.AddTexture(ctx, uid, "cape", hashOf("cape-ref"), "", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserAvatar(ctx, uid, cape); !errors.Is(err, ErrSlotTypeMismatch) {
		t.Fatal("cape avatar", err)
	}
	for i := range 2 {
		wearer := newMeasureUser(t, s, fmt.Sprintf("wear%d@example.com", i), fmt.Sprintf("wear%d", i))
		pid, _, err := s.CreatePlayer(ctx, wearer, fmt.Sprintf("Wear%d", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddClosetEntry(ctx, wearer, cape, ""); err != nil {
			t.Fatal(err)
		}
		wear := func(tx *dbx.Tx) error { return s.setSlotTx(ctx, tx, pid, wearer, "cape", cape, true) }
		erase := func(tx *dbx.Tx) error { return deleteUserTx(ctx, tx, wearer, nil) }
		if i == 0 {
			interleaveTx(t, ctx, s, erase, wear, nil, ErrNotFound)
		} else {
			interleaveTx(t, ctx, s, wear, erase, nil, nil)
		}
		for _, query := range []string{"SELECT COUNT(*) FROM users WHERE id=?", "SELECT COUNT(*) FROM user_closet WHERE user_uid=?", "SELECT COUNT(*) FROM players WHERE uid=?"} {
			var n int
			if err := s.db.QueryRowContext(ctx, query, wearer).Scan(&n); err != nil || n != 0 {
				t.Fatalf("account deletion %s: %d %v", query, n, err)
			}
		}
	}
}
