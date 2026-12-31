package outbound

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// MaxPostBytes bounds the request body of Scoped.Post.
const MaxPostBytes = 64 << 10

// Policy bounds one plugin's outbound HTTP surface.
type Policy struct {
	Hosts          []string
	AllowUserHosts bool
	UserHostPaths  []string
	MaxBytes       int64
	Timeout        time.Duration
	// UserAgent overrides the identifying header. Empty keeps the historical
	// plugin-host value. A caller that represents the station rather than a
	// plugin (the union peer-name read) says so instead of arriving dressed as
	// a plugin runtime.
	UserAgent string
	// AllowLoopback is test-only. Production hosts must never set it.
	AllowLoopback bool
}

// FetchResult carries a response even for non-2xx statuses so plugins can
// distinguish 404/429 from transport failures.
type FetchResult struct {
	Status      int
	ContentType string
	Body        []byte
	RetryAfter  string
}

// PolicyError is a stable, transport-neutral outbound failure.
type PolicyError struct {
	Code    string
	Message string
}

func (e *PolicyError) Error() string { return e.Code + ": " + e.Message }

// Scoped is a per-plugin outbound HTTP client (GET plus a bounded POST). It
// never follows redirects, never carries cookies, and only connects to
// validated public addresses (unless AllowLoopback is set in tests). GET adds
// no credentials; POST only sends the allowlisted headers the plugin passed.
type Scoped struct {
	policy Policy
	http   *http.Client

	mu        sync.Mutex
	hits      map[string][]time.Time
	nextSweep time.Time
}

func NewScoped(p Policy) *Scoped {
	if p.MaxBytes <= 0 {
		p.MaxBytes = 1 << 20
	}
	if p.MaxBytes > 4<<20 {
		p.MaxBytes = 4 << 20
	}
	if p.Timeout <= 0 {
		p.Timeout = 5 * time.Second
	}
	s := &Scoped{policy: p, hits: map[string][]time.Time{}}
	s.http = &http.Client{
		Timeout:   p.Timeout,
		Transport: Transport(p.Timeout, s.dialContext),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return &PolicyError{Code: "net.blocked_redirect", Message: "redirects are not allowed"}
		},
	}
	return s
}

func (s *Scoped) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if s.policy.AllowLoopback {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	return publicDialContext(ctx, network, addr)
}

// userAgent is the identifying header. Plugin traffic keeps the historical
// value; a caller acting for the station itself declares that instead, because
// the peer has a right to know which software is knocking.
func (s *Scoped) userAgent() string {
	if ua := strings.TrimSpace(s.policy.UserAgent); ua != "" {
		return ua
	}
	return "SkinNexus-Plugin/1.0"
}

// prepare validates a target URL against the policy (scheme, userinfo, port,
// host syntax and the declared host/path rules) before any dial or rate slot.
func (s *Scoped) prepare(raw string) (*url.URL, string, *PolicyError) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, "", &PolicyError{Code: "net.invalid_url", Message: "invalid URL"}
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, "", &PolicyError{Code: "net.invalid_url", Message: "only http(s) is allowed"}
	}
	if u.User != nil {
		return nil, "", &PolicyError{Code: "net.invalid_url", Message: "userinfo is not allowed"}
	}
	if u.Port() != "" && u.Port() != "80" && u.Port() != "443" && !s.policy.AllowLoopback {
		return nil, "", &PolicyError{Code: "net.invalid_url", Message: "only ports 80/443 are allowed"}
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(host, ".") || strings.HasSuffix(host, ".local") {
		return nil, "", &PolicyError{Code: "net.blocked_host", Message: "host is not allowed"}
	}
	if net.ParseIP(host) != nil && !s.policy.AllowLoopback {
		return nil, "", &PolicyError{Code: "net.blocked_host", Message: "IP literals are not allowed"}
	}
	staticOK := hostAllowed(host, s.policy.Hosts)
	userOK := false
	if s.policy.AllowUserHosts {
		userOK = userHostPathSafe(u.Path) && pathAllowed(u.Path, s.policy.UserHostPaths)
	}
	if !staticOK && !userOK {
		return nil, "", &PolicyError{Code: "net.blocked_host", Message: "host or path is not allowed"}
	}
	return u, host, nil
}

// Fetch performs a GET after validating host/path policy and rate limits.
func (s *Scoped) Fetch(ctx context.Context, raw string) (FetchResult, error) {
	u, host, perr := s.prepare(raw)
	if perr != nil {
		return FetchResult{}, perr
	}
	if !s.allow(host) {
		return FetchResult{}, &PolicyError{Code: "net.rate_limited", Message: "outbound rate limit exceeded"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, &PolicyError{Code: "net.invalid_url", Message: err.Error()}
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "*/*")
	return s.do(req)
}

// allowedPostHeaders is the closed set Scoped.Post will forward. Everything
// else (Host, Cookie, Proxy-*, X-Forwarded-*, User-Agent, …) is refused so a
// plugin cannot smuggle headers the host never agreed to send.
var allowedPostHeaders = map[string]bool{
	"content-type":  true,
	"accept":        true,
	"authorization": true,
}

// Post performs a bounded POST under the same URL policy and rate limit as
// Fetch. body is capped at MaxPostBytes; headers are limited to the allowlist.
func (s *Scoped) Post(ctx context.Context, raw string, headers map[string]string, body []byte) (FetchResult, error) {
	u, host, perr := s.prepare(raw)
	if perr != nil {
		return FetchResult{}, perr
	}
	if len(body) > MaxPostBytes {
		return FetchResult{}, &PolicyError{Code: "net.invalid_body", Message: "request body exceeds size limit"}
	}
	clean := make(map[string]string, len(headers))
	total := 0
	for k, v := range headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !allowedPostHeaders[lk] {
			return FetchResult{}, &PolicyError{Code: "net.invalid_header", Message: "header is not allowed"}
		}
		if strings.ContainsAny(v, "\r\n\x00") || len(v) > 2048 {
			return FetchResult{}, &PolicyError{Code: "net.invalid_header", Message: "invalid header value"}
		}
		if _, dup := clean[lk]; dup {
			return FetchResult{}, &PolicyError{Code: "net.invalid_header", Message: "duplicate header"}
		}
		total += len(lk) + len(v)
		if total > 8<<10 {
			return FetchResult{}, &PolicyError{Code: "net.invalid_header", Message: "request headers exceed size limit"}
		}
		clean[lk] = v
	}
	if !s.allow(host) {
		return FetchResult{}, &PolicyError{Code: "net.rate_limited", Message: "outbound rate limit exceeded"}
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), reader)
	if err != nil {
		return FetchResult{}, &PolicyError{Code: "net.invalid_url", Message: err.Error()}
	}
	req.Header.Set("User-Agent", s.userAgent())
	if _, ok := clean["accept"]; !ok {
		req.Header.Set("Accept", "*/*")
	}
	for k, v := range clean {
		req.Header.Set(k, v)
	}
	return s.do(req)
}

func (s *Scoped) do(req *http.Request) (FetchResult, error) {
	u := req.URL
	resp, err := s.http.Do(req)
	if err != nil {
		var pe *PolicyError
		if errors.As(err, &pe) {
			return FetchResult{}, pe
		}
		code := "net.unavailable"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = "net.timeout"
		}
		// The transport error text carries the resolved address and the upstream
		// host; the plugin only needs to know the request failed.
		slog.Warn("outbound request failed", "host", u.Host, "error", err)
		return FetchResult{}, &PolicyError{Code: code, Message: "the upstream request failed"}
	}
	defer resp.Body.Close()
	if resp.ContentLength > s.policy.MaxBytes {
		return FetchResult{}, &PolicyError{Code: "net.too_large", Message: "response exceeds size limit"}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, s.policy.MaxBytes+1))
	if err != nil {
		slog.Warn("outbound read failed", "host", u.Host, "error", err)
		return FetchResult{}, &PolicyError{Code: "net.unavailable", Message: "the upstream response could not be read"}
	}
	if int64(len(body)) > s.policy.MaxBytes {
		return FetchResult{}, &PolicyError{Code: "net.too_large", Message: "response exceeds size limit"}
	}
	return FetchResult{
		Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"),
		Body: body, RetryAfter: resp.Header.Get("Retry-After"),
	}, nil
}

// allow enforces 2 requests/second with a burst of 4 per host.
func (s *Scoped) allow(host string) bool {
	now := time.Now()
	cut := now.Add(-time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.After(s.nextSweep) {
		for h, records := range s.hits {
			if len(records) == 0 || !records[len(records)-1].After(cut) {
				delete(s.hits, h)
			}
		}
		s.nextSweep = now.Add(time.Second)
	}
	hits := s.hits[host]
	if len(hits) == 0 && len(s.hits) >= 4096 {
		return false
	}
	keep := hits[:0]
	for _, h := range hits {
		if h.After(cut) {
			keep = append(keep, h)
		}
	}
	if len(keep) >= 4 {
		s.hits[host] = keep
		return false
	}
	s.hits[host] = append(keep, now)
	return true
}

const maxUserHostPathDecodePasses = 8

// userHostPathSafe rejects path syntax that downstream HTTP stacks may treat
// as separators or traversal. url.Parse has already decoded u.Path once, so
// inspect every further decoding layer without normalizing valid paths. The
// pass limit bounds work and rejects residuals that still contain escapes.
func userHostPathSafe(p string) bool {
	if !requestPathSafe(p) {
		return false
	}
	for pass := 0; pass < maxUserHostPathDecodePasses; pass++ {
		decoded, err := url.PathUnescape(p)
		if err != nil || !requestPathSafe(decoded) {
			return false
		}
		if decoded == p {
			return true
		}
		p = decoded
	}
	// A residual without '%' cannot change under PathUnescape. Do not accept a
	// still-changing (or malformed) residual just because it hit the cap.
	return !strings.Contains(p, "%")
}

func requestPathSafe(p string) bool {
	if strings.ContainsAny(p, "\\\x00") {
		return false
	}
	for _, segment := range strings.Split(p, "/") {
		// Matrix parameters ("..;x") are stripped by servlet-style upstreams,
		// which would turn the segment back into a parent reference after this
		// check has approved the prefix.
		base := segment
		if i := strings.IndexByte(base, ';'); i >= 0 {
			base = base[:i]
		}
		if base == "." || base == ".." {
			return false
		}
	}
	return true
}

// pathAllowed pins a user-supplied URL to a path segment the plugin declared.
// Matching at a segment start keeps reverse-proxied installs under /sub/ working
// (that is why this is not HasPrefix), while a prefix that is not absolute — or
// text that merely contains it, "btextures/" against a "textures/" rule — no
// longer opens the door.
func pathAllowed(p string, prefixes []string) bool {
	if p == "" {
		p = "/"
	}
	for _, prefix := range prefixes {
		if !strings.HasPrefix(prefix, "/") {
			continue
		}
		trimmed := strings.TrimRight(prefix, "/")
		if trimmed == "" {
			return true
		}
		for i := 0; i+len(trimmed) <= len(p); i++ {
			if p[i] != '/' || !strings.HasPrefix(p[i:], trimmed) {
				continue
			}
			if rest := i + len(trimmed); rest == len(p) || p[rest] == '/' {
				return true
			}
		}
	}
	return false
}
