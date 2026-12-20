package redact

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Scrubber turns the sensitive shapes that appear in logs, settings and
// environment dumps into stable placeholders for the diagnostics archive.
//
// Rules, applied in this order:
//   - the data directory path → <data>
//   - URL userinfo (scheme://user:pass@host) → scheme://[redacted]@host
//   - query parameters token / code / secret → [redacted]
//   - "Bearer <token>" and JWT-shaped strings → [redacted]
//   - e-mail addresses → <emailN>
//   - public IPv4 / IPv6 addresses → <ipN> (loopback, private, link-local and
//     unspecified addresses stay readable — they are what "works locally"
//     diagnosis needs)
//
// The same value gets the same placeholder across one Scrubber, so two lines
// can be correlated without either revealing the address.
//
// A Scrubber is not safe for concurrent use.
type Scrubber struct {
	dataDir   string
	dataSlash string
	emails    map[string]string
	ips       map[string]string
	nEmail    int
	nIP       int
}

// NewScrubber builds a scrubber that also masks dataDir (both native and
// forward-slash spellings) as <data>.
func NewScrubber(dataDir string) *Scrubber {
	s := &Scrubber{emails: map[string]string{}, ips: map[string]string{}}
	d := strings.TrimRight(strings.TrimSpace(dataDir), `/\`)
	if d != "" {
		s.dataDir = d
		s.dataSlash = strings.ReplaceAll(d, `\`, "/")
	}
	return s
}

var (
	reUserinfo    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`)
	reQuerySecret = regexp.MustCompile(`(?i)([?&](?:token|code|secret)=)[^&\s"'<>]+`)
	reBearer      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	reJWT         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)
	reEmail       = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)+`)
	reIPv4        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6        = regexp.MustCompile(`(?i)(?:[0-9a-f]{0,4}:){2,8}[0-9a-f]{0,4}`)
)

// Scrub applies every rule to text.
func (s *Scrubber) Scrub(text string) string {
	if text == "" {
		return text
	}
	if s.dataDir != "" {
		text = strings.ReplaceAll(text, s.dataDir, "<data>")
		if s.dataSlash != "" && s.dataSlash != s.dataDir {
			text = strings.ReplaceAll(text, s.dataSlash, "<data>")
		}
	}
	text = reUserinfo.ReplaceAllString(text, "${1}[redacted]@")
	text = reQuerySecret.ReplaceAllString(text, "${1}[redacted]")
	text = reBearer.ReplaceAllString(text, "Bearer [redacted]")
	text = reJWT.ReplaceAllString(text, "[redacted]")
	text = reEmail.ReplaceAllStringFunc(text, func(m string) string { return s.emailPlaceholder(m) })
	text = reIPv4.ReplaceAllStringFunc(text, func(m string) string { return s.ipPlaceholder(m) })
	text = reIPv6.ReplaceAllStringFunc(text, func(m string) string { return s.ipPlaceholder(m) })
	return text
}

func (s *Scrubber) emailPlaceholder(v string) string {
	if id, ok := s.emails[v]; ok {
		return id
	}
	s.nEmail++
	if s.emails == nil {
		s.emails = map[string]string{}
	}
	id := "<email" + strconv.Itoa(s.nEmail) + ">"
	s.emails[v] = id
	return id
}

func (s *Scrubber) ipPlaceholder(raw string) string {
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return raw
	}
	key := addr.Unmap().String()
	if id, ok := s.ips[key]; ok {
		return id
	}
	s.nIP++
	if s.ips == nil {
		s.ips = map[string]string{}
	}
	id := "<ip" + strconv.Itoa(s.nIP) + ">"
	s.ips[key] = id
	return id
}
