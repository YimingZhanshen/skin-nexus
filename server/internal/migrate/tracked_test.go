package migrate

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

func TestIsDuplicateCollision(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		// real go-sql-driver format carries the SQLSTATE: "Error 1050 (42S01): …"
		{errors.New("Error 1050 (42S01): Table 'users' already exists"), true},
		{errors.New("Error 1060 (42S21): Duplicate column name 'email_verified'"), true},
		{errors.New("Error 1061 (42000): Duplicate key name 'PRIMARY'"), true},
		{errors.New("Error 1050: Table 'x' already exists"), true},
		// data collisions and everything else must fail loud
		{errors.New("Error 1062 (23000): Duplicate entry 'x' for key 'uniq'"), false},
		{errors.New("Error 1045 (28000): Access denied"), false},
		{errors.New("syntax error near FOR"), false},
	}
	for _, c := range cases {
		if got := isDuplicateCollision(c.err); got != c.want {
			t.Errorf("isDuplicateCollision(%q) = %v, want %v", c.err.Error(), got, c.want)
		}
	}
}

func TestPendingFilesReportsUnmarkedTree(t *testing.T) {
	db, err := dbx.Open(context.Background(), "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := filepath.Join("..", "..", "migrations")
	eng := dialect.SQLite

	pending, err := PendingFiles(db.Underlying(), root, eng)
	if err != nil {
		t.Fatalf("pending on fresh db: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(root, "sqlite", "*.sql"))
	if len(files) == 0 || len(pending) != len(files) {
		t.Fatalf("fresh db pending = %d, want all %d files", len(pending), len(files))
	}
	var n int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("PendingFiles created schema_migrations (n=%d err=%v)", n, err)
	}

	if err := ApplySQLDirTracked(db.Underlying(), root, eng); err != nil {
		t.Fatal(err)
	}
	if pending, err := PendingFiles(db.Underlying(), root, eng); err != nil || len(pending) != 0 {
		t.Fatalf("after apply pending = %v (err %v), want none", pending, err)
	}

	first := filepath.Base(files[0])
	if _, err := db.ExecContext(context.Background(), `DELETE FROM schema_migrations WHERE file = ?`, first); err != nil {
		t.Fatal(err)
	}
	pending, err = PendingFiles(db.Underlying(), root, eng)
	if err != nil || len(pending) != 1 || pending[0] != first {
		t.Fatalf("pending = %v (err %v), want [%s]", pending, err, first)
	}
}

func TestPendingFilesRejectsEmptyTree(t *testing.T) {
	db, err := dbx.Open(context.Background(), "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := PendingFiles(db.Underlying(), t.TempDir(), dialect.SQLite); err == nil {
		t.Fatal("a tree without *.sql files must be an error, not an empty pending list")
	}
}
