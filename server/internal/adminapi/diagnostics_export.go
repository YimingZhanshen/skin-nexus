package adminapi

// Diagnostics archive export (M2.2): one zip the operator can attach to a bug
// report. Every text section goes through redact.Scrubber inside diagbundle;
// secret settings never carry a value here because the bundle reuses the
// settings panel's masked projection (metaFor).

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"skin-nexus/server/internal/diagbundle"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/logx"
	"skin-nexus/server/internal/metrics"
	"skin-nexus/server/internal/migrate"
)

var jobStates = []string{"queued", "running", "paused", "cancelling", "cancelled", "failed", "done"}

// GET /api/admin/v1/diagnostics/export — downloadable zip, audited.
func (b *Backend) handleDiagnosticsExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()
	bundle := b.buildDiagnosticsBundle(ctx, now)
	var buf bytes.Buffer
	if err := bundle.WriteZip(&buf); err != nil {
		writeInternal(r, w, err)
		return
	}
	name := "skin-nexus-diagnostics-" + now.Format("20060102-150405Z") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(buf.Bytes()); err != nil {
		return
	}
	b.Store.InsertAudit(ctx, actorUID(r), "diagnostics_export", map[string]any{
		"bytes": buf.Len(), "files": len(diagbundle.FileList()),
	})
}

func (b *Backend) logDir() string {
	if strings.TrimSpace(b.DataDir) == "" {
		return ""
	}
	return filepath.Join(b.DataDir, logx.LogDirName)
}

func (b *Backend) buildDiagnosticsBundle(ctx context.Context, now time.Time) diagbundle.Bundle {
	return diagbundle.Bundle{
		GeneratedAt: now,
		DataDir:     b.DataDir,
		Summary:     b.bundleSummary(ctx, now),
		Settings:    b.bundleSettings(ctx),
		Env:         bundleEnvNames(os.Environ()),
		Plugins:     b.bundlePlugins(),
		Jobs:        b.bundleJobs(ctx),
		LogTail:     logx.Tail(b.logDir(), diagbundle.TailLimit),
	}
}

func (b *Backend) bundleSummary(ctx context.Context, now time.Time) map[string]any {
	hostname, _ := os.Hostname()
	started := ""
	uptime := int64(0)
	if !b.StartedAt.IsZero() {
		started = b.StartedAt.UTC().Format(time.RFC3339)
		uptime = int64(time.Since(b.StartedAt).Seconds())
	}
	dbVer, err := b.Store.ServerVersion(ctx)
	if err != nil {
		dbVer = "?"
	}
	migVer, err := b.Store.MigrationVersion(ctx)
	if err != nil {
		migVer = "?"
	}
	pending := []string{}
	pendingErr := ""
	if b.MigrationsDir != "" {
		if files, perr := migrate.PendingFiles(b.Store.DB(), b.MigrationsDir, b.Store.Engine()); perr != nil {
			pendingErr = perr.Error()
		} else if len(files) > 0 {
			pending = files
		}
	}
	var metricsBuf bytes.Buffer
	_ = metrics.Default.WriteText(&metricsBuf)
	return map[string]any{
		"generated_at": now.Format(time.RFC3339),
		"version":      b.Version,
		"build": map[string]string{
			"commit": b.BuildCommit, "time": b.BuildTime, "branch": b.BuildBranch,
		},
		"runtime": map[string]any{
			"go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH,
			"hostname": hostname, "pid": os.Getpid(), "started_at": started, "uptime_seconds": uptime,
		},
		"site": map[string]string{
			"name": b.SiteName, "base_url": b.BaseURL, "listen": b.Listen,
			"data_dir": b.DataDir, "migrations_dir": b.MigrationsDir,
		},
		"database": map[string]any{
			"engine": string(b.Store.Engine()), "version": dbVer, "migration": migVer,
			"pending": pending, "pending_error": pendingErr,
		},
		"diagnostics": b.diagnostics(ctx),
		"metrics":     metricsBuf.String(),
	}
}

// bundleSettings reuses the settings panel's masked projection: a secret
// carries only secret=true and set=whether a value exists.
func (b *Backend) bundleSettings(ctx context.Context) []settingMeta {
	out := make([]settingMeta, 0, len(settingsWhitelist))
	for _, s := range settingsWhitelist {
		out = append(out, b.metaFor(ctx, s))
	}
	return out
}

// bundleEnvNames lists which sensitive-prefix variables are set — never values.
func bundleEnvNames(environ []string) []string {
	names := []string{}
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(name, "SKIN_") || name == "ADMIN_TOKEN" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (b *Backend) bundlePlugins() []map[string]any {
	out := []map[string]any{}
	if b.plugins == nil || b.plugins.Host == nil {
		return out
	}
	for _, st := range b.plugins.Host.List() {
		out = append(out, map[string]any{
			"name": st.Name, "version": st.Version, "enabled": st.Enabled,
			"state": st.State, "last_error": st.LastError,
		})
	}
	return out
}

func (b *Backend) bundleJobs(ctx context.Context) map[string]any {
	counts := map[string]int{}
	dead := []map[string]any{}
	if b.Jobs == nil {
		return map[string]any{"counts": counts, "dead_letters": dead}
	}
	for _, st := range jobStates {
		_, total, err := b.Jobs.List(ctx, "", st, 1, 1)
		if err != nil {
			return map[string]any{"counts": counts, "dead_letters": dead, "error": err.Error()}
		}
		counts[st] = total
	}
	if rows, _, err := b.Jobs.List(ctx, "", "failed", 1, 20); err == nil {
		for _, j := range rows {
			dead = append(dead, map[string]any{
				"id": j.ID, "plugin": j.Plugin, "handler": j.Handler,
				"attempts": j.Attempts, "max_attempts": j.MaxAttempts,
				"last_error": j.LastError, "updated_at": j.UpdatedAt.UTC().Format(time.RFC3339),
			})
		}
	}
	return map[string]any{"counts": counts, "dead_letters": dead}
}

// GET /api/admin/v1/diagnostics/logs — newest-first paged view of the log files.
// The files are only ever read from <DataDir>/logs; request parameters select
// lines, they never choose a path.
func (b *Backend) handleDiagnosticsLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	level := strings.ToLower(strings.TrimSpace(q.Get("level")))
	switch level {
	case "", "debug", "info", "warn", "error":
	default:
		writeErrCode(w, http.StatusBadRequest, "unknown log level", i18n.MsgInvalidValue)
		return
	}
	query := strings.TrimSpace(q.Get("q"))
	if utf8.RuneCountInString(query) > 200 {
		query = string([]rune(query)[:200])
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := logx.ReadEntries(logx.ReadOptions{
		Dir:    b.logDir(),
		Level:  strings.ToUpper(level),
		Query:  query,
		Cursor: q.Get("cursor"),
		Limit:  limit,
	})
	if err != nil {
		if strings.HasPrefix(err.Error(), "logx: bad cursor") {
			writeErrCode(w, http.StatusBadRequest, "bad cursor", i18n.MsgInvalidValue)
			return
		}
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":     res.Entries,
		"next_cursor": res.NextCursor,
	})
}
