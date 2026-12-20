package diagbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func readZip(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip is unreadable: %v", err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestWriteZipCarriesEveryFileAndRedactsText(t *testing.T) {
	now := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)
	b := Bundle{
		GeneratedAt: now,
		DataDir:     `/data/skin-nexus`,
		Summary: map[string]any{
			"site":   map[string]any{"data_dir": "/data/skin-nexus", "base_url": "https://skin.example.com"},
			"owner":  "admin@example.com",
			"peer":   "203.0.113.10",
			"secret": "Bearer abc.def.ghi",
		},
		Settings: []map[string]any{
			{"key": "smtp_pass", "secret": true, "set": true, "value": ""},
			{"key": "smtp_user", "value": "mailer@example.com"},
		},
		Env:     []string{"SKIN_DATABASE_DSN", "ADMIN_TOKEN"},
		Plugins: []map[string]any{{"name": "demo", "version": "1.0.0", "state": "loaded"}},
		Jobs:    map[string]any{"counts": map[string]int{"failed": 1}, "dead_letters": []any{map[string]any{"id": "j1", "last_error": "dial 198.51.100.4 failed"}}},
		LogTail: []byte("level=INFO msg=\"login alice@example.com from 198.51.100.4 via /data/skin-nexus/logs/x\"\nlevel=ERROR msg=\"token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig rejected\"\n"),
	}
	var buf bytes.Buffer
	if err := b.WriteZip(&buf); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, buf.Bytes())
	for _, name := range FileList() {
		if _, ok := got[name]; !ok {
			t.Errorf("archive missing %s", name)
		}
	}
	if len(got) != len(FileList()) {
		t.Errorf("archive has %d entries, want %d: %v", len(got), len(FileList()), got)
	}
	summary := got["summary.json"]
	for _, leaked := range []string{"admin@example.com", "203.0.113.10", "/data/skin-nexus", "abc.def.ghi"} {
		if strings.Contains(summary, leaked) {
			t.Errorf("summary.json leaked %q:\n%s", leaked, summary)
		}
	}
	for _, want := range []string{"<email1>", "<ip1>", "<data>", "[redacted]"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary.json missing placeholder %q:\n%s", want, summary)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(summary), &parsed); err != nil {
		t.Fatalf("scrubbed summary.json is not valid JSON: %v\n%s", err, summary)
	}
	settings := got["settings.json"]
	if !strings.Contains(settings, `"secret": true`) || strings.Contains(settings, "mailer@example.com") {
		t.Errorf("settings.json not masked as expected:\n%s", settings)
	}
	tail := got["logs/tail.log"]
	for _, leaked := range []string{"alice@example.com", "198.51.100.4", "/data/skin-nexus"} {
		if strings.Contains(tail, leaked) {
			t.Errorf("tail.log leaked %q:\n%s", leaked, tail)
		}
	}
	if !strings.Contains(tail, "<email") || !strings.Contains(tail, "<ip") {
		t.Errorf("tail.log missing placeholders:\n%s", tail)
	}
	// Same value, same placeholder: the IP in jobs.json and in the log tail is
	// one address, so both sections must name it identically.
	if !strings.Contains(got["jobs.json"], "<ip2>") || !strings.Contains(tail, "<ip2>") {
		t.Errorf("same address should carry one placeholder across files:\n%s\n%s", got["jobs.json"], tail)
	}
	if !strings.Contains(got["env.json"], "SKIN_DATABASE_DSN") || !strings.Contains(got["env.json"], "ADMIN_TOKEN") {
		t.Errorf("env.json missing variable names:\n%s", got["env.json"])
	}
	if !strings.Contains(got["README.txt"], "脱敏规则") || !strings.Contains(got["README.txt"], "自行打开各文件检查") {
		t.Errorf("README.txt missing required sections:\n%s", got["README.txt"])
	}
}

func TestWriteZipFillsEmptySections(t *testing.T) {
	var buf bytes.Buffer
	if err := (Bundle{}).WriteZip(&buf); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, buf.Bytes())
	if len(got) != len(FileList()) {
		t.Fatalf("empty bundle entries = %d, want %d", len(got), len(FileList()))
	}
	if !strings.Contains(got["env.json"], `"set": []`) {
		t.Errorf("env.json = %s", got["env.json"])
	}
	if !strings.Contains(got["jobs.json"], "dead_letters") {
		t.Errorf("jobs.json = %s", got["jobs.json"])
	}
}
