package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"skin-nexus/server/internal/backup"
	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/store"
)

// backupBeforeMigrate snapshots a SQLite database when pending migration
// files exist. MySQL and PostgreSQL cannot be snapshotted safely from here —
// they only get a warning pointing at mysqldump / pg_dump. The returned path
// is empty when nothing was pending. Any snapshot error is returned so the
// boot can refuse to migrate without a rollback point.
func backupBeforeMigrate(ctx context.Context, cfg *config.Config, st *store.Mysql) (string, error) {
	pending, err := migrate.PendingFiles(st.DB(), cfg.MigrationsDir, st.Engine())
	if err != nil || len(pending) == 0 {
		// An unreadable tree is reported by ApplySQLDirTracked a moment later.
		return "", nil
	}
	if st.Engine() != dialect.SQLite {
		slog.Warn("migrate: pending migrations on a non-SQLite database — take a dump (mysqldump / pg_dump) before upgrading if you may need to roll back",
			"engine", string(st.Engine()), "pending", len(pending))
		return "", nil
	}
	dir := filepath.Join(cfg.DataDir, backup.DirName)
	path, err := backup.PreMigrate(ctx, st.DB(), dir, backup.Keep, time.Now())
	if err != nil {
		return "", err
	}
	slog.Info("migrate: pre-migration SQLite backup written", "path", path, "pending", len(pending))
	return path, nil
}
