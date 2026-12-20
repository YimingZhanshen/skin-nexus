package backup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openMemoryDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE before_migrate (id INTEGER PRIMARY KEY, note TEXT); INSERT INTO before_migrate (note) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	return db
}

// snapshotSchema reads the table names of a snapshot file.
func snapshotTables(t *testing.T, path string) map[string]bool {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatalf("open snapshot %s: %v", path, err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatalf("read snapshot schema: %v", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out[name] = true
	}
	return out
}

func TestPreMigrateWritesOpenablePreMigrationSnapshot(t *testing.T) {
	db := openMemoryDB(t)
	dir := filepath.Join(t.TempDir(), DirName)
	now := time.Date(2026, 12, 21, 4, 5, 6, 0, time.UTC)
	path, err := PreMigrate(context.Background(), db, dir, Keep, now)
	if err != nil {
		t.Fatalf("PreMigrate: %v", err)
	}
	if filepath.Base(path) != "pre-migrate-20261221-040506.db" {
		t.Errorf("snapshot name = %q", filepath.Base(path))
	}
	// The snapshot is a real database holding the pre-migration schema.
	tables := snapshotTables(t, path)
	if !tables["before_migrate"] {
		t.Fatalf("snapshot tables = %v, want before_migrate", tables)
	}
	if tables["after_migrate"] {
		t.Fatal("snapshot must not contain a table that did not exist yet")
	}
	// The migration runs on the live database only; the snapshot stays behind.
	if _, err := db.Exec(`CREATE TABLE after_migrate (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if snapshotTables(t, path)["after_migrate"] {
		t.Fatal("snapshot changed after the live database migrated")
	}
}

func TestPreMigrateKeepsOnlyNewestSnapshots(t *testing.T) {
	db := openMemoryDB(t)
	dir := filepath.Join(t.TempDir(), DirName)
	base := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)
	var paths []string
	for i := 0; i < 5; i++ {
		p, err := PreMigrate(context.Background(), db, dir, 3, base.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
		paths = append(paths, filepath.Base(p))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("kept %d files, want 3: %v", len(entries), entries)
	}
	for _, gone := range paths[:2] {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("old snapshot %s should have been pruned", gone)
		}
	}
	name, _, _, ok := Latest(dir)
	if !ok || name != paths[4] {
		t.Errorf("Latest = %q (%v), want %q", name, ok, paths[4])
	}
}

func TestSnapshotRefusesToOverwriteAndHandlesUnwritablePath(t *testing.T) {
	db := openMemoryDB(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "one.db")
	if _, err := Snapshot(context.Background(), db, out); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if _, err := Snapshot(context.Background(), db, out); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second snapshot error = %v, want already exists", err)
	}
	// A path under a regular file cannot be created.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(context.Background(), db, filepath.Join(blocker, "sub", "x.db")); err == nil {
		t.Fatal("snapshot under a regular file must fail")
	}
	if _, err := Snapshot(context.Background(), db, ""); err == nil {
		t.Fatal("empty output path must fail")
	}
}

func TestLatestReportsNothingWithoutSnapshots(t *testing.T) {
	if _, _, _, ok := Latest(t.TempDir()); ok {
		t.Fatal("empty directory reported a latest snapshot")
	}
	if _, _, _, ok := Latest(filepath.Join(t.TempDir(), "missing")); ok {
		t.Fatal("missing directory reported a latest snapshot")
	}
}
