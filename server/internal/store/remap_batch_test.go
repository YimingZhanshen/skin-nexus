package store

import (
	"fmt"
	"strings"
	"testing"
)

func TestRemapBatchOrderingAndAtomicity(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := t.Context()
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	seed := make(map[string]string)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 1; i <= 602; i++ {
		if _, err := tx.ExecContext(ctx, "INSERT INTO uuid_map(name,uuid,player_id) VALUES(?,?,?)", fmt.Sprint(i), id(i), i); err != nil {
			t.Fatal(err)
		}
		seed[id(i)] = id(i + 1000)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER reject_tail BEFORE UPDATE ON uuid_map WHEN OLD.player_id=602
		BEGIN SELECT RAISE(ABORT,'tail update refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RemapUUIDs(ctx, seed); err == nil || !strings.Contains(err.Error(), "tail update refused") {
		t.Fatal(err)
	}
	check := func(pid, want int) {
		t.Helper()
		var got string
		if err := s.db.QueryRowContext(ctx, "SELECT uuid FROM uuid_map WHERE player_id=?", pid).Scan(&got); err != nil || got != id(want) {
			t.Fatal(pid, got, err)
		}
	}
	check(1, 1)
	check(301, 301)
	check(602, 602)
	// Sorting the raw keys (including whitespace) moves the same row twice.
	// The ordinary spelling of 2 now addresses the row originally at 1.
	batch := map[string]string{
		" " + id(2): id(901),
		id(1):       id(2),
		id(2):       id(902),
		id(3):       id(901),
		id(4):       id(4),
		id(5):       "invalid",
		id(6):       strings.ToUpper(id(999)),
		id(900):     id(903),
	}
	applied, skipped, err := s.RemapUUIDs(ctx, batch)
	if err != nil || applied != 4 || skipped != 4 {
		t.Fatal(applied, skipped, err)
	}
	check(1, 902)
	check(2, 901)
	check(3, 3)
	check(6, 999)
}
