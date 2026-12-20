// Package backup snapshots the SQLite database before schema migrations run.
//
// SQLite is a single file, so VACUUM INTO produces a consistent snapshot even
// in WAL mode while the site keeps serving. MySQL and PostgreSQL cannot be
// snapshotted safely from inside the application (mysqldump / pg_dump own that
// job); the boot path only warns there and the CLI prints the right command.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// DirName is the subdirectory of the data directory holding snapshots.
	DirName = "backups"
	// PreMigratePrefix names automatic snapshots taken before applying pending
	// migration files.
	PreMigratePrefix = "pre-migrate-"
	// ManualPrefix names snapshots written by `skin-nexus backup`.
	ManualPrefix = "manual-"
	// Keep is how many pre-migrate snapshots automatic pruning retains.
	Keep = 3
	// stampLayout sorts chronologically as plain text.
	stampLayout = "20060102-150405"
)

// Snapshot writes a consistent copy of db to out. It refuses to overwrite an
// existing file, creates the parent directory 0700, and tightens the snapshot
// to 0600.
func Snapshot(ctx context.Context, db *sql.DB, out string) (string, error) {
	if strings.TrimSpace(out) == "" {
		return "", errors.New("backup: empty output path")
	}
	if _, err := os.Stat(out); err == nil {
		return "", fmt.Errorf("backup: %s already exists", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("backup: stat %s: %w", out, err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return "", fmt.Errorf("backup: create directory: %w", err)
	}
	// Bound parameter, not string concatenation: the filename never becomes SQL.
	// SQLite evaluates the filename as an expression, so VACUUM INTO ? works on
	// every engine version this project ships (modernc sqlite 3.54).
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", out); err != nil {
		_ = os.Remove(out)
		return "", fmt.Errorf("backup: vacuum into: %w", err)
	}
	if err := os.Chmod(out, 0o600); err != nil {
		return "", fmt.Errorf("backup: chmod snapshot: %w", err)
	}
	return out, nil
}

// PreMigrate snapshots db to dir/pre-migrate-<UTC>.db and keeps only the newest
// keep pre-migrate snapshots.
func PreMigrate(ctx context.Context, db *sql.DB, dir string, keep int, now time.Time) (string, error) {
	if keep <= 0 {
		keep = Keep
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("backup: create directory: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	stamp := now.UTC().Format(stampLayout)
	out := filepath.Join(dir, PreMigratePrefix+stamp+".db")
	for i := 2; ; i++ {
		if _, err := os.Stat(out); errors.Is(err, os.ErrNotExist) {
			break
		}
		out = filepath.Join(dir, fmt.Sprintf("%s%s-%d.db", PreMigratePrefix, stamp, i))
	}
	path, err := Snapshot(ctx, db, out)
	if err != nil {
		return "", err
	}
	Prune(dir, keep)
	return path, nil
}

// Prune deletes the oldest pre-migrate snapshots beyond keep. It is
// best-effort: failing to remove an old file never fails the backup that was
// just written.
func Prune(dir string, keep int) []string {
	if keep <= 0 {
		keep = Keep
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, PreMigratePrefix) || !strings.HasSuffix(n, ".db") {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	var removed []string
	if len(names) > keep {
		for _, n := range names[:len(names)-keep] {
			if os.Remove(filepath.Join(dir, n)) == nil {
				removed = append(removed, n)
			}
		}
	}
	return removed
}

// Latest reports the newest pre-migrate snapshot in dir.
func Latest(dir string) (name string, size int64, mod time.Time, ok bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", 0, time.Time{}, false
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, PreMigratePrefix) || !strings.HasSuffix(n, ".db") {
			continue
		}
		if n > name {
			name = n
		}
	}
	if name == "" {
		return "", 0, time.Time{}, false
	}
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		return "", 0, time.Time{}, false
	}
	return name, info.Size(), info.ModTime().UTC(), true
}
