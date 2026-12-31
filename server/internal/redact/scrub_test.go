package redact

import (
	"strings"
	"testing"
)

func TestScrubberMasksSensitiveShapes(t *testing.T) {
	sc := NewScrubber(`C:\srv\skin-data`)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"email", "login for alice@example.com failed", "login for <email1> failed"},
		{"public ipv4", "request from 203.0.113.9 blocked", "request from <ip1> blocked"},
		{"private ipv4 kept", "forwarded 192.168.1.20 10.0.0.5 127.0.0.1", "forwarded 192.168.1.20 10.0.0.5 127.0.0.1"},
		{"public ipv6", "peer 2001:4860:4860::8888 connected", "peer <ip2> connected"},
		{"loopback ipv6 kept", "dial tcp [::1]:8080 failed", "dial tcp [::1]:8080 failed"},
		{"bearer", "Authorization: Bearer abc.def-123", "Authorization: Bearer [redacted]"},
		{"jwt", "token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c rejected", "token [redacted] rejected"},
		{"url userinfo", "dsn postgres://skin:topsecret@db.internal:5432/skin", "dsn postgres://[redacted]@db.internal:5432/skin"},
		{"query token", "GET /reset?token=abc123&lang=zh", "GET /reset?token=[redacted]&lang=zh"},
		{"query code and secret", "/cb?code=xyz&client_secret=qqq&ok=1", "/cb?code=[redacted]&client_secret=qqq&ok=1"},
		{"data dir windows", `open C:\srv\skin-data\textures\a.png failed`, "open <data>\\textures\\a.png failed"},
		{"data dir slash", "open C:/srv/skin-data/logs/x.log failed", "open <data>/logs/x.log failed"},
	}
	for _, c := range cases {
		if got := sc.Scrub(c.in); got != c.want {
			t.Errorf("%s:\n in  %q\n got %q\n want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestScrubberKeepsNumberingStablePerValue(t *testing.T) {
	sc := NewScrubber("")
	in := "a@example.com -> 203.0.113.7; b@example.com -> 203.0.113.8; a@example.com again"
	got := sc.Scrub(in)
	want := "<email1> -> <ip1>; <email2> -> <ip2>; <email1> again"
	if got != want {
		t.Fatalf("scrub = %q, want %q", got, want)
	}
	// A fresh scrubber starts numbering over; it never shares state across archives.
	if got := NewScrubber("").Scrub("c@example.com"); got != "<email1>" {
		t.Fatalf("fresh scrubber = %q", got)
	}
}

func TestScrubberLeavesAlreadySafeTextAlone(t *testing.T) {
	sc := NewScrubber("/data/skin-nexus")
	for _, in := range []string{
		"level=INFO msg=\"server started\" listen=:8080",
		"time=2026-12-21T03:45:35.087+08:00 level=WARN msg=slow",
		"version 3.54.1 sqlite",
	} {
		if got := sc.Scrub(in); got != in {
			t.Errorf("safe text changed:\n in  %q\n got %q", in, got)
		}
	}
	if !strings.Contains(sc.Scrub("https://skin.example.com/path?x=1"), "skin.example.com") {
		t.Error("hostnames must stay readable")
	}
}
