package logx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Entry is one log line as the diagnostics viewer shows it. Time, Level and
// Msg are best-effort fields parsed from the slog text format; Line is always
// the raw line.
type Entry struct {
	Time  string `json:"time,omitempty"`
	Level string `json:"level,omitempty"`
	Msg   string `json:"msg,omitempty"`
	Line  string `json:"line"`
}

// ReadOptions drives ReadEntries.
type ReadOptions struct {
	Dir string
	// Level filters on an exact level name (DEBUG/INFO/WARN/ERROR), case
	// insensitive. Empty keeps every line.
	Level string
	// Query is a case-insensitive substring filter over the raw line.
	Query string
	// Cursor is the opaque next_cursor of a previous call; empty starts at the
	// newest line.
	Cursor string
	// Limit is the maximum number of entries returned (default 200, cap 500).
	Limit int
	// MaxScan bounds how many bytes one call reads across files (default 8 MiB).
	MaxScan int64
}

// ReadResult is one page, newest line first.
type ReadResult struct {
	Entries    []Entry `json:"entries"`
	NextCursor string  `json:"next_cursor,omitempty"`
}

const (
	DefaultReadLimit = 200
	MaxReadLimit     = 500
	DefaultMaxScan   = int64(8 << 20)
	readChunk        = int64(64 << 10)
	maxLogFilesScan  = 1000
)

// logFiles lists the rotated log files newest first: skin-nexus.log, .1, .2 …
// Stops at the first gap so a trimmed history does not cost a stat per slot.
func logFiles(dir string) []string {
	var out []string
	for i := 0; i < maxLogFilesScan; i++ {
		p := filepath.Join(dir, LogFileName)
		if i > 0 {
			p += "." + strconv.Itoa(i)
		}
		if _, err := os.Stat(p); err != nil {
			break
		}
		out = append(out, p)
	}
	return out
}

// parseCursor reads "<fileIndex>:<endOffset>"; -1 means the end of that file.
func parseCursor(c string) (int, int64, error) {
	parts := strings.SplitN(c, ":", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("logx: bad cursor %q", c)
	}
	idx, err := strconv.Atoi(parts[0])
	if err != nil || idx < 0 {
		return 0, 0, fmt.Errorf("logx: bad cursor %q", c)
	}
	off, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || off < -1 {
		return 0, 0, fmt.Errorf("logx: bad cursor %q", c)
	}
	return idx, off, nil
}

func formatCursor(idx int, off int64) string {
	return strconv.Itoa(idx) + ":" + strconv.FormatInt(off, 10)
}

// ReadEntries reads log lines newest first, bounded by limit entries and
// maxScan bytes per call. The caller pages older lines by passing NextCursor
// back as Cursor; an empty NextCursor means there is nothing older.
func ReadEntries(opt ReadOptions) (ReadResult, error) {
	res := ReadResult{Entries: []Entry{}}
	if strings.TrimSpace(opt.Dir) == "" {
		return res, nil
	}
	limit := opt.Limit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}
	maxScan := opt.MaxScan
	if maxScan <= 0 {
		maxScan = DefaultMaxScan
	}
	files := logFiles(opt.Dir)
	if len(files) == 0 {
		return res, nil
	}
	idx, off := 0, int64(-1)
	if opt.Cursor != "" {
		i, o, err := parseCursor(opt.Cursor)
		if err != nil {
			return res, err
		}
		idx, off = i, o
	}
	if idx >= len(files) {
		return res, nil
	}
	levelWant := strings.ToUpper(strings.TrimSpace(opt.Level))
	q := strings.ToLower(strings.TrimSpace(opt.Query))
	var scanned int64

	for idx < len(files) && scanned < maxScan {
		f, err := os.Open(files[idx])
		if err != nil {
			if os.IsNotExist(err) {
				idx++
				off = -1
				continue
			}
			return res, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return res, err
		}
		size := info.Size()
		if off < 0 || off > size {
			off = size
		}
		if off == 0 {
			_ = f.Close()
			idx++
			off = -1
			continue
		}
		// Collect a window ending at off, walking backwards until it starts on
		// a line boundary (file start, after a newline, or just after the
		// first complete line break). Bounded by the scan budget plus one
		// chunk so a tiny budget cannot loop on the same partial line.
		winStart := off
		var chunks [][]byte
		var data []byte
		var base int64
		boundaryOK := false
		hardCap := maxScan + readChunk
		for {
			if winStart <= 0 {
				base = 0
				boundaryOK = true
				break
			}
			if scanned >= hardCap {
				break
			}
			n := readChunk
			if n > winStart {
				n = winStart
			}
			if rem := hardCap - scanned; n > rem {
				n = rem
			}
			buf := make([]byte, n)
			if _, rerr := f.ReadAt(buf, winStart-n); rerr != nil {
				_ = f.Close()
				return res, rerr
			}
			chunks = append(chunks, buf)
			winStart -= n
			scanned += n

			total := 0
			for _, c := range chunks {
				total += len(c)
			}
			combined := make([]byte, 0, total)
			for i := len(chunks) - 1; i >= 0; i-- {
				combined = append(combined, chunks[i]...)
			}
			if winStart <= 0 {
				data = combined
				base = 0
				boundaryOK = true
				break
			}
			var prev [1]byte
			if _, rerr := f.ReadAt(prev[:], winStart-1); rerr != nil {
				_ = f.Close()
				return res, rerr
			}
			if prev[0] == '\n' {
				data = combined
				base = winStart
				boundaryOK = true
				break
			}
			if nl := bytes.IndexByte(combined, '\n'); nl >= 0 && nl+1 < len(combined) {
				// Drop the incomplete leading line; the next call will read it
				// whole starting from base.
				data = combined[nl+1:]
				base = winStart + int64(nl+1)
				boundaryOK = true
				break
			}
		}
		_ = f.Close()
		if !boundaryOK {
			// A single line longer than the hard cap: skip it and continue
			// from the window start so the page still makes progress.
			idx++
			off = -1
			if winStart > 0 {
				res.NextCursor = formatCursor(idx-1, winStart)
			}
			return res, nil
		}

		// Walk complete lines newest to oldest. Positions are absolute:
		// bytes [base, base+len(data)) map to file offsets [base, end).
		pos := len(data)
		for pos > 0 {
			for pos > 0 && data[pos-1] == '\n' {
				pos--
			}
			if pos == 0 {
				break
			}
			nl := bytes.LastIndexByte(data[:pos], '\n')
			lineStart := nl + 1
			line := data[lineStart:pos]
			abs := base + int64(lineStart)
			if entry, ok := matchLine(line, levelWant, q); ok {
				res.Entries = append(res.Entries, entry)
				if len(res.Entries) >= limit {
					if abs > 0 || idx+1 < len(files) {
						res.NextCursor = formatCursor(idx, abs)
					}
					return res, nil
				}
			}
			pos = nl
		}
		if base > 0 {
			// More lines exist earlier in this file.
			res.NextCursor = formatCursor(idx, base)
			return res, nil
		}
		idx++
		off = -1
	}
	if idx < len(files) {
		// Scan budget exhausted at a file boundary: continue with the older
		// file on the next call.
		res.NextCursor = formatCursor(idx, -1)
	}
	return res, nil
}

var (
	reLevel = regexp.MustCompile(`(?:^|\s)level=([A-Za-z]+)`)
	reTime  = regexp.MustCompile(`(?:^|\s)time=("[^"]*"|\S+)`)
	reMsg   = regexp.MustCompile(`(?:^|\s)msg=("(?:[^"\\]|\\.)*"|\S+)`)
)

func matchLine(line []byte, levelWant, q string) (Entry, bool) {
	s := strings.TrimRight(string(line), "\r")
	if s == "" {
		return Entry{}, false
	}
	e := parseEntry(s)
	if levelWant != "" && !strings.EqualFold(e.Level, levelWant) {
		return Entry{}, false
	}
	if q != "" && !strings.Contains(strings.ToLower(s), q) {
		return Entry{}, false
	}
	return e, true
}

func parseEntry(s string) Entry {
	e := Entry{Line: s}
	if strings.HasPrefix(s, "{") {
		var obj struct {
			Time  string `json:"time"`
			Level string `json:"level"`
			Msg   string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			e.Time, e.Level, e.Msg = obj.Time, strings.ToUpper(obj.Level), obj.Msg
			return e
		}
	}
	if m := reLevel.FindStringSubmatch(s); len(m) == 2 {
		e.Level = strings.ToUpper(m[1])
	}
	if m := reTime.FindStringSubmatch(s); len(m) == 2 {
		e.Time = unquoteField(m[1])
	}
	if m := reMsg.FindStringSubmatch(s); len(m) == 2 {
		e.Msg = unquoteField(m[1])
	}
	return e
}

func unquoteField(v string) string {
	if len(v) >= 2 && v[0] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
	}
	return v
}

// Tail returns the newest maxBytes of the log files, in chronological order
// (oldest line first), starting at a line boundary. Missing files yield nil.
func Tail(dir string, maxBytes int64) []byte {
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	files := logFiles(dir)
	if len(files) == 0 {
		return nil
	}
	remaining := maxBytes
	truncated := false
	var chunks [][]byte // newest first
	for _, p := range files {
		if remaining <= 0 {
			break
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			continue
		}
		size := info.Size()
		n := size
		if n > remaining {
			n = remaining
			truncated = true
		}
		if n > 0 {
			buf := make([]byte, n)
			if _, rerr := f.ReadAt(buf, size-n); rerr == nil {
				chunks = append(chunks, buf)
				remaining -= n
			}
		}
		_ = f.Close()
	}
	total := 0
	for _, c := range chunks {
		total += len(c)
	}
	out := make([]byte, 0, total)
	for i := len(chunks) - 1; i >= 0; i-- {
		out = append(out, chunks[i]...)
	}
	if truncated {
		if nl := bytes.IndexByte(out, '\n'); nl >= 0 {
			out = out[nl+1:]
		} else {
			out = nil
		}
	}
	return out
}
