package logx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Log file rotation
// -----------------
// The process logs to stderr (for `docker logs`) and to
// <DataDir>/logs/skin-nexus.log. The file is size-capped: a write that would
// push it past maxBytes rotates first (skin-nexus.log → .1 → .2 …) and at most
// maxFiles files are kept in total, the current one included. Both limits are
// atomics so the settings panel can change them while the process is running.
//
// A log file is an operational convenience, never something an HTTP request
// depends on: when the disk is full, the directory vanished or the file cannot
// be reopened, Write drops the bytes, emits a rate-limited warning on stderr
// and returns normally. The stderr side of the fan-out keeps working.

const (
	// LogDirName is the subdirectory of the data directory that holds the
	// rotated log files.
	LogDirName = "logs"
	// LogFileName is the current (newest) log file inside LogDirName.
	LogFileName = "skin-nexus.log"

	// DefaultMaxFileMB and DefaultMaxFiles mirror the panel defaults for the
	// log_max_file_mb / log_max_files options.
	DefaultMaxFileMB = 10
	DefaultMaxFiles  = 5
	MinMaxFileMB     = 1
	MaxMaxFileMB     = 100
	MinMaxFiles      = 2
	MaxMaxFiles      = 20

	warnEvery = 60 * time.Second
)

// RotatingWriter is an io.Writer over a size-rotated log file. It is safe for
// concurrent use.
type RotatingWriter struct {
	mu       sync.Mutex
	dir      string
	path     string
	maxBytes atomic.Int64
	maxFiles atomic.Int64
	file     *os.File
	size     int64
	closed   bool
	now      func() time.Time
	warnOut  io.Writer
	lastWarn atomic.Int64 // unix nanoseconds of the last warning; 0 = none
}

// NewRotatingWriter opens (creating if needed) dir/skin-nexus.log with 0600
// permissions on a 0700 directory. maxBytes <= 0 falls back to the default
// 10 MB; maxFiles outside [MinMaxFiles, MaxMaxFiles] falls back or clamps.
func NewRotatingWriter(dir string, maxBytes int64, maxFiles int) (*RotatingWriter, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("logx: empty log directory")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileMB << 20
	}
	if maxFiles < MinMaxFiles {
		maxFiles = DefaultMaxFiles
	}
	if maxFiles > MaxMaxFiles {
		maxFiles = MaxMaxFiles
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("logx: create log directory: %w", err)
	}
	// MkdirAll does not tighten an existing directory; the log directory only
	// ever holds daemon output, so 0700 is safe to enforce.
	_ = os.Chmod(dir, 0o700)
	w := &RotatingWriter{
		dir:     dir,
		path:    filepath.Join(dir, LogFileName),
		now:     time.Now,
		warnOut: os.Stderr,
	}
	w.maxBytes.Store(maxBytes)
	w.maxFiles.Store(int64(maxFiles))
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

// Path is the current log file's full path.
func (w *RotatingWriter) Path() string { return w.path }

// SetLimits updates the size cap and retained file count. A shrunken file
// count trims the oldest rotated files immediately; a shrunken size cap takes
// effect on the next write.
func (w *RotatingWriter) SetLimits(maxBytes int64, maxFiles int) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileMB << 20
	}
	if maxFiles < MinMaxFiles {
		maxFiles = MinMaxFiles
	}
	if maxFiles > MaxMaxFiles {
		maxFiles = MaxMaxFiles
	}
	w.maxBytes.Store(maxBytes)
	w.maxFiles.Store(int64(maxFiles))
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trimLocked(maxFiles)
}

// Limits reports the active limits (test and diagnostics helper).
func (w *RotatingWriter) Limits() (int64, int) {
	return w.maxBytes.Load(), int(w.maxFiles.Load())
}

// Write appends p, rotating first when the current file would exceed its cap.
// A filesystem failure is reported to the caller as an error, never a panic,
// and the next Write retries opening the file.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	if w.file == nil {
		if err := w.openLocked(); err != nil {
			w.warnLocked("open", err)
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes.Load() {
		if err := w.rotateLocked(); err != nil {
			w.warnLocked("rotate", err)
		}
	}
	if w.file == nil {
		if err := w.openLocked(); err != nil {
			w.warnLocked("open", err)
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	if err != nil {
		// A full or vanished disk must not wedge logging: drop the handle and
		// let the next write try again.
		_ = w.file.Close()
		w.file = nil
		w.size = 0
		w.warnLocked("write", err)
		return n, err
	}
	w.size += int64(n)
	if n < len(p) {
		w.warnLocked("write", io.ErrShortWrite)
		return n, io.ErrShortWrite
	}
	return n, nil
}

// Close closes the current file; later writes are discarded.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *RotatingWriter) openLocked() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.size = info.Size()
	return nil
}

// rotateLocked closes the current file, shifts the kept backups, drops the
// oldest and opens a fresh current file. It must be called with w.mu held.
func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.size = 0
	max := int(w.maxFiles.Load())
	w.trimLocked(max)
	// The oldest kept backup slot is max-1: it is dropped, then .1…(max-2)
	// shift up by one, then the current file becomes .1.
	_ = os.Remove(w.path + "." + strconv.Itoa(max-1))
	for i := max - 2; i >= 1; i-- {
		old := w.path + "." + strconv.Itoa(i)
		if _, err := os.Stat(old); err != nil {
			continue
		}
		_ = os.Rename(old, w.path+"."+strconv.Itoa(i+1))
	}
	if _, err := os.Stat(w.path); err == nil {
		if err := os.Rename(w.path, w.path+".1"); err != nil {
			// Rename can fail on Windows when a reader holds the file; keep
			// writing to the current file rather than losing the log output.
			if oerr := w.openLocked(); oerr != nil {
				return oerr
			}
			return fmt.Errorf("rename current: %w", err)
		}
	}
	return w.openLocked()
}

// trimLocked deletes numbered backups beyond what maxFiles keeps. Slots are
// 1..maxFiles-1 (the current file occupies the last slot), so anything at
// maxFiles or above is stale — including files left over from a larger limit.
func (w *RotatingWriter) trimLocked(maxFiles int) {
	for i := maxFiles; i < 1000; i++ {
		err := os.Remove(w.path + "." + strconv.Itoa(i))
		if err != nil {
			return
		}
	}
}

// warnLocked prints at most one stderr notice per warnEvery interval. It
// writes directly to warnOut so a broken log file cannot recurse through slog.
func (w *RotatingWriter) warnLocked(op string, err error) {
	now := w.now().UnixNano()
	last := w.lastWarn.Load()
	if last != 0 && now-last < int64(warnEvery) {
		return
	}
	w.lastWarn.Store(now)
	if w.warnOut != nil {
		fmt.Fprintf(w.warnOut, "logx: log file %s failed: %v (further warnings suppressed)\n", op, err)
	}
}

// fanout forwards every record to each handler that accepts its level. A
// handler error is ignored on purpose: logging must never make a caller fail.
type fanout struct {
	handlers []slog.Handler
}

func (f fanout) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range f.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (f fanout) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range f.handlers {
		if h.Enabled(ctx, r.Level) {
			_ = h.Handle(ctx, r.Clone())
		}
	}
	return nil
}

func (f fanout) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(f.handlers))
	for i, h := range f.handlers {
		next[i] = h.WithAttrs(attrs)
	}
	return fanout{handlers: next}
}

func (f fanout) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(f.handlers))
	for i, h := range f.handlers {
		next[i] = h.WithGroup(name)
	}
	return fanout{handlers: next}
}

// Install replaces the process-wide slog default with a text handler on stderr
// fanned out to a rotating file under dataDir/logs. When the directory cannot
// be created the process keeps logging to stderr alone and says so once.
func Install(dataDir string, maxBytes int64, maxFiles int) *RotatingWriter {
	stderr := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		slog.SetDefault(slog.New(stderr))
		slog.Warn("logx: file logging disabled (empty data directory)")
		return nil
	}
	dir := filepath.Join(trimmed, LogDirName)
	w, err := NewRotatingWriter(dir, maxBytes, maxFiles)
	if err != nil {
		slog.SetDefault(slog.New(stderr))
		slog.Warn("logx: file logging disabled", "dir", dir, "error", err)
		return nil
	}
	fileH := slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(fanout{handlers: []slog.Handler{stderr, fileH}}))
	return w
}
