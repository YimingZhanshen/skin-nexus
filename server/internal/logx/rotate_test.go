package logx

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestRotatingWriterRotatesAndKeepsConfiguredCount(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, 10, 3) // current + .1 + .2
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Each write is 4 bytes; a 10-byte cap rotates before the third write.
	for i := 0; i < 12; i++ {
		if _, err := w.Write([]byte(fmt.Sprintf("l%02d\n", i))); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if _, err := os.Stat(w.Path() + ".3"); err == nil {
		t.Fatalf("kept more backups than maxFiles allows: .3 exists")
	}
	if _, err := os.Stat(w.Path() + ".2"); err != nil {
		t.Fatalf("expected .2 to exist: %v", err)
	}
	// The newest file holds the last lines; the oldest data is gone.
	cur := readFile(t, w.Path())
	if !strings.Contains(cur, "l11") {
		t.Fatalf("current file missing newest line:\n%s", cur)
	}
	// 4 bytes per line, 10-byte cap → a rotation every second line. With three
	// files kept, the rows left are l06..l11: base l10/l11, .1 l08/l09, .2 l06/l07.
	oldest := readFile(t, w.Path()+".2")
	if !strings.Contains(oldest, "l06") || !strings.Contains(oldest, "l07") || strings.Contains(oldest, "l05") {
		t.Fatalf(".2 should hold the oldest kept batch:\n%s", oldest)
	}
	// Every line across the kept files is intact (no torn writes).
	var all strings.Builder
	for _, p := range []string{w.Path(), w.Path() + ".1", w.Path() + ".2"} {
		all.WriteString(readFile(t, p))
	}
	for i := 6; i < 12; i++ {
		if !strings.Contains(all.String(), fmt.Sprintf("l%02d\n", i)) {
			t.Errorf("line l%02d lost across rotation", i)
		}
	}
	for i := 0; i < 6; i++ {
		if strings.Contains(all.String(), fmt.Sprintf("l%02d\n", i)) {
			t.Errorf("line l%02d should have been dropped by rotation", i)
		}
	}
}

func TestRotatingWriterSetLimitsTrimsOldFiles(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, 8, 6)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := 0; i < 40; i++ {
		if _, err := w.Write([]byte(fmt.Sprintf("x%02d\n", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(w.Path() + ".4"); err != nil {
		t.Fatalf("expected 5 parts (.1..4) before shrink: %v", err)
	}
	w.SetLimits(8, 2)
	if _, err := os.Stat(w.Path() + ".1"); err != nil {
		t.Fatalf(".1 must survive a shrink to 2 files: %v", err)
	}
	if _, err := os.Stat(w.Path() + ".2"); err == nil {
		t.Fatalf(".2 must be deleted after shrinking to 2 files")
	}
}

func TestRotatingWriterConcurrentWritesKeepEveryLine(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, 64, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	const workers, perWorker = 8, 25
	var wg sync.WaitGroup
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				_, _ = w.Write([]byte(fmt.Sprintf("w%d-%02d\n", g, i)))
			}
		}(g)
	}
	wg.Wait()
	var all strings.Builder
	all.WriteString(readFile(t, w.Path()))
	for i := 1; i < 20; i++ {
		if b, err := os.ReadFile(w.Path() + fmt.Sprintf(".%d", i)); err == nil {
			all.WriteString(string(b))
		}
	}
	for g := 0; g < workers; g++ {
		for i := 0; i < perWorker; i++ {
			if !strings.Contains(all.String(), fmt.Sprintf("w%d-%02d\n", g, i)) {
				t.Errorf("lost line w%d-%02d", g, i)
			}
		}
	}
}

func TestRotatingWriterWriteFailureDegradesAndWarnsOnce(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, 1024, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var warns bytes.Buffer
	w.warnOut = &warns
	now := time.Unix(1_700_000_000, 0)
	w.now = func() time.Time { return now }

	// Make the log path a directory so reopening fails.
	w.mu.Lock()
	_ = w.file.Close()
	w.file = nil
	w.mu.Unlock()
	if err := os.Remove(w.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(w.Path(), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Write([]byte("one\n")); err == nil {
		t.Fatal("write to a directory path should fail")
	}
	if _, err := w.Write([]byte("two\n")); err == nil {
		t.Fatal("second write should still fail cleanly")
	}
	if got := strings.Count(warns.String(), "logx: log file"); got != 1 {
		t.Fatalf("warnings = %d (%q), want 1 within the throttle window", got, warns.String())
	}
	now = now.Add(2 * time.Minute)
	if _, err := w.Write([]byte("three\n")); err == nil {
		t.Fatal("still failing")
	}
	if got := strings.Count(warns.String(), "logx: log file"); got != 2 {
		t.Fatalf("warnings after window = %d, want 2", got)
	}
}

func TestFanoutReachesEveryHandlerAndCarriesAttrs(t *testing.T) {
	var a, b bytes.Buffer
	h := fanout{handlers: []slog.Handler{
		slog.NewTextHandler(&a, nil),
		slog.NewTextHandler(&b, nil),
	}}
	logger := slog.New(h.WithAttrs([]slog.Attr{slog.String("component", "test")}).WithGroup("g"))
	logger.Warn("hello", "n", 3)
	for name, buf := range map[string]*bytes.Buffer{"a": &a, "b": &b} {
		out := buf.String()
		for _, want := range []string{"level=WARN", "msg=hello", "component=test", "g.n=3"} {
			if !strings.Contains(out, want) {
				t.Errorf("handler %s missing %q: %s", name, want, out)
			}
		}
	}
}

func TestInstallWritesFileAndKeepsDefaultRestorable(t *testing.T) {
	prev := slog.Default()
	dir := t.TempDir()
	w := Install(dir, 1<<20, 3)
	if w == nil {
		t.Fatal("Install returned nil writer")
	}
	slog.Info("install probe", "k", "v")
	_ = w.Close()
	slog.SetDefault(prev)
	if prev != nil {
		slog.SetDefault(prev)
	}
	cur := readFile(t, filepath.Join(dir, LogDirName, LogFileName))
	if !strings.Contains(cur, "install probe") || !strings.Contains(cur, "k=v") {
		t.Fatalf("file log missing the probe line:\n%s", cur)
	}
	file := filepath.Join(dir, LogDirName, LogFileName)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("log file mode = %o, want 600", info.Mode().Perm())
		}
	}
	// A non-writable location falls back to stderr-only without panicking.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Install(blocker, 1<<20, 3); got != nil {
		got.Close()
		t.Fatal("install under a regular file must fall back to stderr only")
	}
}

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadEntriesPagesNewestFirstWithoutDuplicates(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 0; i < 25; i++ {
		lines = append(lines, fmt.Sprintf("time=2026-12-21T00:00:%02dZ level=%s msg=\"line %02d\"", i%60, []string{"INFO", "WARN", "ERROR"}[i%3], i))
	}
	writeLines(t, filepath.Join(dir, LogFileName), lines)

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		res, err := ReadEntries(ReadOptions{Dir: dir, Limit: 7, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, e := range res.Entries {
			if seen[e.Line] {
				t.Fatalf("duplicate line across pages: %q", e.Line)
			}
			seen[e.Line] = true
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
		if pages > 20 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != len(lines) {
		t.Fatalf("recovered %d lines, want %d", len(seen), len(lines))
	}
	// First page is newest first.
	res, err := ReadEntries(ReadOptions{Dir: dir, Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 3 || !strings.Contains(res.Entries[0].Line, "line 24") || !strings.Contains(res.Entries[2].Line, "line 22") {
		t.Fatalf("first page order wrong: %+v", res.Entries)
	}
	if res.Entries[0].Level != "INFO" || res.Entries[0].Msg != "line 24" || res.Entries[0].Time == "" {
		t.Fatalf("parsed fields wrong: %+v", res.Entries[0])
	}
}

func TestReadEntriesSmallScanBudgetStillRecoversEverything(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, fmt.Sprintf("time=2026-12-21T00:00:00Z level=INFO msg=row%02d", i))
	}
	writeLines(t, filepath.Join(dir, LogFileName), lines)
	writeLines(t, filepath.Join(dir, LogFileName+".1"), []string{
		"time=2026-12-20T00:00:00Z level=INFO msg=older-1",
		"time=2026-12-20T00:00:01Z level=INFO msg=older-0",
	})
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 60; i++ {
		res, err := ReadEntries(ReadOptions{Dir: dir, Limit: 5, MaxScan: 37, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range res.Entries {
			if seen[e.Line] {
				t.Fatalf("duplicate line: %q", e.Line)
			}
			seen[e.Line] = true
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	if len(seen) != len(lines)+2 {
		t.Fatalf("recovered %d lines, want %d", len(seen), len(lines)+2)
	}
	if !seen["time=2026-12-20T00:00:01Z level=INFO msg=older-0"] {
		t.Fatal("older rotated file line missing")
	}
}

func TestReadEntriesFiltersByLevelAndKeyword(t *testing.T) {
	dir := t.TempDir()
	writeLines(t, filepath.Join(dir, LogFileName), []string{
		"time=2026-12-21T00:00:00Z level=INFO msg=started server",
		"time=2026-12-21T00:00:01Z level=WARN msg=\"disk almost full\" db=1",
		"time=2026-12-21T00:00:02Z level=ERROR msg=\"upload failed\" err=EMFILE",
		"time=2026-12-21T00:00:03Z level=ERROR msg=\"upload failed again\" err=ENOSPC",
	})
	res, err := ReadEntries(ReadOptions{Dir: dir, Level: "error"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("level filter returned %d entries, want 2: %+v", len(res.Entries), res.Entries)
	}
	res, err = ReadEntries(ReadOptions{Dir: dir, Query: "UPLOAD"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("keyword filter returned %d entries, want 2", len(res.Entries))
	}
	res, err = ReadEntries(ReadOptions{Dir: dir, Level: "warn", Query: "disk"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || !strings.Contains(res.Entries[0].Line, "disk almost full") {
		t.Fatalf("combined filter = %+v", res.Entries)
	}
	if _, err := ReadEntries(ReadOptions{Dir: dir, Cursor: "garbage"}); err == nil {
		t.Fatal("bad cursor must be rejected")
	}
}

func TestTailReturnsChronologicalTailAcrossRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	writeLines(t, filepath.Join(dir, LogFileName+".1"), []string{"old-1", "old-2", "old-3"})
	writeLines(t, filepath.Join(dir, LogFileName), []string{"new-1", "new-2"})
	got := string(Tail(dir, 1<<20))
	want := "old-1\nold-2\nold-3\nnew-1\nnew-2\n"
	if got != want {
		t.Fatalf("tail = %q, want %q", got, want)
	}
	// Truncation keeps the newest bytes and starts at a line boundary.
	got = string(Tail(dir, 9))
	if got != "new-2\n" {
		t.Fatalf("small tail = %q, want newest line only", got)
	}
	got = string(Tail(dir, 12))
	if got != "new-1\nnew-2\n" {
		t.Fatalf("exact newest-file tail = %q", got)
	}
	if Tail(filepath.Join(dir, "missing"), 100) != nil {
		t.Fatal("missing dir should return nil")
	}
}
