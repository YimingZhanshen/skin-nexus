package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/store"
)

func writeMigration(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "sqlite")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func snapshotHasTable(t *testing.T, path, table string) bool {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
		t.Fatalf("query snapshot: %v", err)
	}
	return n > 0
}

// backupBeforeMigrate is the boot-time hook: a pending SQLite migration must
// leave an openable snapshot of the pre-migration schema behind, and the file
// must keep that old shape after the live database moves on.
func TestBackupBeforeMigrateSnapshotsPendingSQLiteTree(t *testing.T) {
	root := t.TempDir()
	migRoot := filepath.Join(root, "migrations")
	writeMigration(t, migRoot, "0001_base.sql", "CREATE TABLE base_t (id INTEGER PRIMARY KEY);")
	dbPath := filepath.Join(root, "site.db")
	st, err := store.Open("", "sqlite:"+dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := migrate.ApplySQLDirTracked(st.DB(), migRoot, st.Engine()); err != nil {
		t.Fatal(err)
	}
	// No pending files yet → no snapshot.
	cfg := &config.Config{DataDir: filepath.Join(root, "data"), MigrationsDir: migRoot}
	if path, err := backupBeforeMigrate(context.Background(), cfg, st); err != nil || path != "" {
		t.Fatalf("no pending: path=%q err=%v", path, err)
	}
	writeMigration(t, migRoot, "0002_next.sql", "CREATE TABLE added_t (id INTEGER PRIMARY KEY);")
	path, err := backupBeforeMigrate(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("backupBeforeMigrate: %v", err)
	}
	if path == "" || !strings.Contains(filepath.Base(path), "pre-migrate-") {
		t.Fatalf("backup path = %q", path)
	}
	if !snapshotHasTable(t, path, "base_t") || snapshotHasTable(t, path, "added_t") {
		t.Fatal("snapshot should hold only the pre-migration schema")
	}
	if err := migrate.ApplySQLDirTracked(st.DB(), migRoot, st.Engine()); err != nil {
		t.Fatal(err)
	}
	var live int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='added_t'`).Scan(&live); err != nil || live != 1 {
		t.Fatalf("live db after migration missing added_t: n=%d err=%v", live, err)
	}
	if snapshotHasTable(t, path, "added_t") {
		t.Fatal("snapshot changed after the live database migrated")
	}
	// A second pending cycle takes a fresh snapshot and keeps both.
	writeMigration(t, migRoot, "0003_more.sql", "CREATE TABLE more_t (id INTEGER PRIMARY KEY);")
	path2, err := backupBeforeMigrate(context.Background(), cfg, st)
	if err != nil || path2 == "" || path2 == path {
		t.Fatalf("second snapshot: path=%q err=%v", path2, err)
	}
}

func TestBackupBeforeMigrateFailsWhenBackupPathUnwritable(t *testing.T) {
	root := t.TempDir()
	migRoot := filepath.Join(root, "migrations")
	writeMigration(t, migRoot, "0001_base.sql", "CREATE TABLE base_t (id INTEGER PRIMARY KEY);")
	st, err := store.Open("", "sqlite:"+filepath.Join(root, "site.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := migrate.ApplySQLDirTracked(st.DB(), migRoot, st.Engine()); err != nil {
		t.Fatal(err)
	}
	writeMigration(t, migRoot, "0002_next.sql", "CREATE TABLE added_t (id INTEGER PRIMARY KEY);")
	// DataDir is a regular file, so <data>/backups cannot be created.
	blocker := filepath.Join(root, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: blocker, MigrationsDir: migRoot}
	if _, err := backupBeforeMigrate(context.Background(), cfg, st); err == nil {
		t.Fatal("backup failure must be reported so boot can abort")
	}
}
