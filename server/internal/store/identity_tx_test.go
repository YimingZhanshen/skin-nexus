package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

func TestIdentityDeletionInterleavings(t *testing.T) {
	checkIdentityDeletion(t, openSQLiteStore(t))
}

func checkIdentityDeletion(t *testing.T, s *Mysql) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	owner := newMeasureUser(t, s, "before@example.org", "before")
	other := newMeasureUser(t, s, "after@example.org", "after")
	create := func(name string) (int64, string) {
		t.Helper()
		pid, uuid, err := s.CreatePlayer(ctx, owner, name)
		if err != nil {
			t.Fatal(err)
		}
		return pid, uuid
	}

	// The original owner's read is still valid when the transfer begins.
	// Hold the transfer uncommitted until the stale request tries to delete.
	pid, uuid := create("Handoff")
	if p, err := s.PlayerByID(ctx, pid); err != nil || p.UID != owner {
		t.Fatal(p, err)
	}
	interleaveTx(t, ctx, s, func(tx *dbx.Tx) error {
		if err := lockUser(ctx, tx, other); err != nil {
			return err
		}
		if err := lockPlayer(ctx, tx, pid); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE players SET uid=? WHERE id=?", other, pid)
		return err
	}, func(tx *dbx.Tx) error {
		_, _, err := deletePlayerTx(ctx, tx, pid, owner)
		return err
	}, nil, ErrNotFound)
	for _, uid := range []int64{0, owner} {
		if _, _, err := s.DeleteOwnedPlayer(ctx, pid, uid); !errors.Is(err, ErrNotFound) {
			t.Fatal("former owner deleted player", err)
		}
	}
	if p, err := s.PlayerByID(ctx, pid); err != nil || p.UID != other || p.UUID != uuid {
		t.Fatal(p, err)
	}
	if got, name, err := s.AdminDeletePlayer(ctx, pid); err != nil || got != uuid || name != "Handoff" {
		t.Fatal(got, name, err)
	}

	pid, uuid = create("BeforeMove")
	next := fmt.Sprintf("%032x", 9876)
	var deleted, renamed string
	interleaveTx(t, ctx, s, func(tx *dbx.Tx) error {
		if _, err := applyRemap(ctx, tx, []uuidMove{{uuid, next}}, slices.Sorted(slices.Values([]string{uuid, next}))); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE players SET name=? WHERE id=?", "AfterMove", pid); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE uuid_map SET name=? WHERE player_id=?", "AfterMove", pid)
		return err
	}, func(tx *dbx.Tx) error {
		var err error
		deleted, renamed, err = deletePlayerTx(ctx, tx, pid, owner)
		return err
	}, nil, nil)
	if deleted != next || renamed != "AfterMove" {
		t.Fatal("stale retirement", deleted, renamed)
	}

	// A legacy writer may lock only uuid_map. A join against the last
	// committed snapshot would read the old UUID and delete the new one
	// after waiting. The locking read must observe the move or retry.
	pid, uuid = create("MappingOnly")
	next = fmt.Sprintf("%032x", 9877)
	move, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer move.Rollback()
	if _, err := move.ExecContext(ctx, "UPDATE uuid_map SET uuid=? WHERE uuid=?", next, uuid); err != nil {
		t.Fatal(err)
	}
	removed := make(chan error, 1)
	go func() {
		var err error
		deleted, renamed, err = s.AdminDeletePlayer(ctx, pid)
		removed <- err
	}()
	waitIdentityWriter(t, ctx, s, removed, 2)
	if s.Engine() != dialect.SQLite {
		waitPlayerLocked(t, ctx, s, pid, removed)
	}
	if err := move.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil || deleted != next || renamed != "MappingOnly" {
		t.Fatal("stale admin retirement", deleted, renamed, err)
	}

	// Low player id owns the last UUID, high player id the first. A and B
	// are separated by more than one 800-key remap chunk.
	low, first := create("LowID")
	high, second := create("HighID")
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	a, b := id(1), id(5000)
	if low >= high {
		t.Fatal("reversed fixture")
	}
	if err := s.ConvergeUUID(ctx, first, b); err != nil {
		t.Fatal(err)
	}
	if err := s.ConvergeUUID(ctx, second, a); err != nil {
		t.Fatal(err)
	}
	batch := map[string]string{a: id(7001), b: id(7002)}
	for i := 2; i <= 810; i++ {
		batch[id(i)] = id(i + 9000)
	}
	// Pin A without locking a player. A deletion that visits B first
	// would form a cycle when the holder of A requests B.
	gate, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := readUUIDRows(ctx, gate, []string{a}, true); err != nil {
		t.Fatal(err)
	}
	var retired [][2]string
	erased := make(chan error, 1)
	go func() {
		var err error
		retired, err = s.DeleteUserReturningProfiles(ctx, owner)
		erased <- err
	}()
	waitIdentityWriter(t, ctx, s, erased, 2)
	if s.Engine() != dialect.SQLite {
		for _, pid := range []int64{low, high} {
			waitPlayerLocked(t, ctx, s, pid, erased)
		}
		if _, err := readUUIDRows(ctx, gate, []string{b}, true); err != nil {
			t.Fatal("inverted mapping locks", err)
		}
	}
	remapped := make(chan error, 1)
	var applied, skipped int
	go func() {
		var err error
		applied, skipped, err = s.RemapUUIDs(ctx, batch)
		remapped <- err
	}()
	waitIdentityWriter(t, ctx, s, remapped, 3)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-erased; err != nil {
		t.Fatal("delete", err)
	}
	if err := <-remapped; err != nil {
		t.Fatal("remap", err)
	}
	if applied+skipped != len(batch) || len(retired) != 2 {
		t.Fatal(applied, skipped, retired)
	}
	// SQLite can grant either queued writer the file first.
	if applied == 2 {
		a, b = id(7001), id(7002)
	} else if applied != 0 {
		t.Fatal("partial remap", applied)
	}
	if !slices.Contains(retired, [2]string{b, "LowID"}) || !slices.Contains(retired, [2]string{a, "HighID"}) {
		t.Fatal("retired wrong profiles", retired)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM uuid_map WHERE player_id IN (?,?)", low, high).Scan(&n); err != nil || n != 0 {
		t.Fatal("dangling mappings", n, err)
	}
}

// Acquiring a pool connection precedes locking the players. Poll with
// explicit transactions (MariaDB ignores FOR UPDATE in autocommit mode).
func waitPlayerLocked(t *testing.T, ctx context.Context, s *Mysql, pid int64, done <-chan error) {
	t.Helper()
	for {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		probe, stop := context.WithTimeout(ctx, 200*time.Millisecond)
		err = lockPlayer(probe, tx, pid)
		expired := probe.Err()
		stop()
		tx.Rollback()
		if err != nil && expired == context.DeadlineExceeded && ctx.Err() == nil {
			return
		}
		if err != nil {
			t.Fatalf("probe player %d: %v", pid, err)
		}
		select {
		case err := <-done:
			t.Fatalf("writer did not wait: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
}

func waitIdentityWriter(t *testing.T, ctx context.Context, s *Mysql, done <-chan error, inUse int) {
	t.Helper()
	for s.db.Stats().InUse < inUse {
		select {
		case err := <-done:
			t.Fatalf("operation bypassed lock: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
}
