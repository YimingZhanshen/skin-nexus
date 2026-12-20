package adminapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/logx"
)

func seedLogs(t *testing.T, dataDir string, lines []string) {
	t.Helper()
	dir := filepath.Join(dataDir, logx.LogDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, logx.LogFileName), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticsExportZipAndAudit(t *testing.T) {
	b := newDiagBackend(t)
	b.DataDir = t.TempDir()
	b.Version = "0.8.0-test"
	b.MigrationsDir = filepath.Join("..", "..", "migrations")
	if err := b.Store.SetOption(context.Background(), "smtp_pass", "super-secret-smtp-pw"); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.SetOption(context.Background(), "site_url", "https://skin.example.com"); err != nil {
		t.Fatal(err)
	}
	seedLogs(t, b.DataDir, []string{
		`time=2026-12-21T00:00:00Z level=INFO msg="login for alice@example.com from 203.0.113.7"`,
		`time=2026-12-21T00:00:01Z level=ERROR msg="upload failed" err=EMFILE`,
	})

	w := httptest.NewRecorder()
	b.handleDiagnosticsExport(w, httptest.NewRequest("GET", "/api/admin/v1/diagnostics/export", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("export status = %d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type = %q", ct)
	}
	cd := w.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment") || !strings.Contains(cd, "skin-nexus-diagnostics-") || !strings.HasSuffix(cd, `.zip"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("export body is not a zip: %v", err)
	}
	got := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(rc); err != nil {
			t.Fatal(err)
		}
		_ = rc.Close()
		got[f.Name] = buf.String()
	}
	for _, name := range []string{"summary.json", "settings.json", "env.json", "plugins.json", "jobs.json", "logs/tail.log", "README.txt"} {
		if _, ok := got[name]; !ok {
			t.Errorf("zip missing %s (have %v)", name, got)
		}
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(got["summary.json"]), &summary); err != nil {
		t.Fatalf("summary.json invalid JSON: %v\n%s", err, got["summary.json"])
	}
	if summary["version"] != "0.8.0-test" {
		t.Errorf("summary version = %v", summary["version"])
	}
	if _, ok := summary["diagnostics"]; !ok {
		t.Error("summary.json missing diagnostics items")
	}
	if db, _ := summary["database"].(map[string]any); db == nil {
		t.Error("summary.json missing database section")
	} else if pend, ok := db["pending"].([]any); !ok || len(pend) != 0 {
		t.Errorf("summary database.pending = %#v, want empty JSON array", db["pending"])
	}
	if !strings.Contains(got["settings.json"], `"log_max_file_mb"`) {
		t.Error("settings.json missing log_max_file_mb")
	}
	if strings.Contains(got["settings.json"], "super-secret-smtp-pw") {
		t.Errorf("settings.json leaked a secret value:\n%s", got["settings.json"])
	}
	if !strings.Contains(got["settings.json"], `"smtp_pass"`) || !strings.Contains(got["settings.json"], `"set": true`) {
		t.Errorf("settings.json should mark the secret as set:\n%s", got["settings.json"])
	}
	tail := got["logs/tail.log"]
	for _, leaked := range []string{"alice@example.com", "203.0.113.7"} {
		if strings.Contains(tail, leaked) {
			t.Errorf("tail.log leaked %q:\n%s", leaked, tail)
		}
	}
	if !strings.Contains(tail, "<email1>") || !strings.Contains(tail, "<ip1>") {
		t.Errorf("tail.log not scrubbed with numbered placeholders:\n%s", tail)
	}
	if n := auditCount(t, b, "diagnostics_export"); n != 1 {
		t.Errorf("diagnostics_export audit rows = %d, want 1", n)
	}
}

func TestDiagnosticsLogsPagingAndFilters(t *testing.T) {
	b := newDiagBackend(t)
	b.DataDir = t.TempDir()
	seedLogs(t, b.DataDir, []string{
		`time=2026-12-21T00:00:00Z level=INFO msg="server started"`,
		`time=2026-12-21T00:00:01Z level=WARN msg="slow query" route=/skinlib`,
		`time=2026-12-21T00:00:02Z level=ERROR msg="upload failed" route=/api/v1/textures`,
		`time=2026-12-21T00:00:03Z level=ERROR msg="upload failed again" route=/api/v1/textures`,
	})

	get := func(qs string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		b.handleDiagnosticsLogs(w, httptest.NewRequest("GET", "/api/admin/v1/diagnostics/logs"+qs, nil))
		return w
	}
	type logsResp struct {
		Entries []struct {
			Level string `json:"level"`
			Msg   string `json:"msg"`
			Line  string `json:"line"`
		} `json:"entries"`
		NextCursor string `json:"next_cursor"`
	}
	w := get("")
	if w.Code != http.StatusOK {
		t.Fatalf("logs status = %d body=%s", w.Code, w.Body.String())
	}
	var page1 logsResp
	if err := json.Unmarshal(w.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if len(page1.Entries) != 4 || page1.Entries[0].Msg != "upload failed again" {
		t.Fatalf("first page = %+v", page1.Entries)
	}
	// Paging with limit=2 walks the whole file newest-first without repeats.
	var all []string
	cursor := ""
	for i := 0; i < 5; i++ {
		w := get("/?limit=2&cursor=" + cursor)
		var p logsResp
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		for _, e := range p.Entries {
			all = append(all, e.Msg)
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if len(all) != 4 || all[0] != "upload failed again" || all[3] != "server started" {
		t.Fatalf("paged msgs = %v", all)
	}
	w = get("/?level=ERROR")
	var errs logsResp
	if err := json.Unmarshal(w.Body.Bytes(), &errs); err != nil {
		t.Fatal(err)
	}
	if len(errs.Entries) != 2 || errs.Entries[0].Level != "ERROR" {
		t.Fatalf("level filter = %+v", errs.Entries)
	}
	w = get("/?q=slow")
	var slow logsResp
	if err := json.Unmarshal(w.Body.Bytes(), &slow); err != nil {
		t.Fatal(err)
	}
	if len(slow.Entries) != 1 || slow.Entries[0].Msg != "slow query" {
		t.Fatalf("query filter = %+v", slow.Entries)
	}
	if w := get("/?level=bogus"); w.Code != http.StatusBadRequest {
		t.Errorf("bad level status = %d, want 400", w.Code)
	}
	if w := get("/?cursor=not-a-cursor"); w.Code != http.StatusBadRequest {
		t.Errorf("bad cursor status = %d, want 400", w.Code)
	}
}

func TestBundleEnvNamesListsOnlySensitivePrefixes(t *testing.T) {
	names := bundleEnvNames([]string{
		"SKIN_DATABASE_DSN=postgres://u:p@h/db",
		"ADMIN_TOKEN=secret",
		"PATH=/usr/bin",
		"skinner_lower=1",
		"SKIN_LOG_LEVEL=debug",
	})
	want := []string{"ADMIN_TOKEN", "SKIN_DATABASE_DSN", "SKIN_LOG_LEVEL"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("env names = %v, want %v", names, want)
	}
}

func TestBundleJobsCountsAndDeadLetters(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "job-dead-1", "failed")
	seedJob(t, js, "job-queued-1", "queued")
	b.DataDir = t.TempDir()
	summary := b.bundleJobs(context.Background())
	counts, _ := summary["counts"].(map[string]int)
	if counts["failed"] != 1 || counts["queued"] != 1 || counts["done"] != 0 {
		t.Fatalf("job counts = %v", counts)
	}
	dead, _ := summary["dead_letters"].([]map[string]any)
	if len(dead) != 1 || dead[0]["id"] != "job-dead-1" {
		t.Fatalf("dead letters = %v", dead)
	}
	// A backend without the queue still produces a well-formed section.
	plain := newDiagBackend(t)
	empty := plain.bundleJobs(context.Background())
	if len(empty["dead_letters"].([]map[string]any)) != 0 {
		t.Fatalf("plain backend dead letters = %v", empty)
	}
	if _, ok := empty["counts"].(map[string]int); !ok {
		t.Fatalf("plain backend counts = %v", empty["counts"])
	}
}
