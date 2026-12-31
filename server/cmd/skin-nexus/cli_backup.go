package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"skin-nexus/server/internal/backup"
	"skin-nexus/server/internal/dialect"
)

// runBackup writes a manual SQLite snapshot. Automatic pre-migration
// snapshots happen at boot; this command is for "I want a copy right now"
// (before an upgrade, before touching data). MySQL and PostgreSQL get the
// dump command instead and exit 2 — pretending to back them up from here
// would be the dangerous kind of lie.
func runBackup(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	out := fs.String("out", "", "write the snapshot to this path (default <data>/backups/manual-<UTC>.db)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: backup [--out <path>]")
	}
	cfg, st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	if st.Engine() != dialect.SQLite {
		fmt.Fprintln(stdout, "backup: automatic snapshots are SQLite-only; this database needs a dump tool:")
		switch st.Engine() {
		case dialect.MySQL:
			fmt.Fprintln(stdout, "  mysqldump --single-transaction --routines --triggers -u USER -p DBNAME > backup.sql")
		case dialect.Postgres:
			fmt.Fprintln(stdout, "  pg_dump -Fc -U USER DBNAME -f backup.dump")
		default:
			fmt.Fprintf(stdout, "  (unknown engine %s)\n", st.Engine())
		}
		return &exitError{code: 2, msg: "this database engine needs a manual dump (see the guidance above)"}
	}
	target := *out
	if target == "" {
		target = filepath.Join(cfg.DataDir, backup.DirName, backup.ManualPrefix+time.Now().UTC().Format("20060102-150405Z")+".db")
	}
	path, err := backup.Snapshot(context.Background(), st.DB(), target)
	if err != nil {
		return err
	}
	info, _ := os.Stat(path)
	size := int64(0)
	if info != nil {
		size = info.Size()
	}
	fmt.Fprintf(stdout, "backup written: %s (%d bytes)\n", path, size)
	return nil
}
