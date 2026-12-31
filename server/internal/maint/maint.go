// Package maint is the manual maintenance-mode gate.
//
// While maintenance_enabled is on, only signed-in administrators (a
// skin_session resolving to users.permission > 0) keep using the site.
// Everyone else can still do what a sign-in needs — the login shell, its API
// calls, password reset, email verification, setup, health probes and static
// assets — and keeps reaching game-facing protocol endpoints unless
// maintenance_block_protocols is on. Everything else answers 503: an HTML
// maintenance page for pages, the usual {error, code, message} envelope under
// /api/, and a plain 503 for blocked protocol endpoints.
package maint

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

	"skin-nexus/server/internal/announce"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/webi18n"
)

// Kind classifies a request path for maintenance mode.
type Kind int

const (
	// Open paths keep working for everyone: a visitor must be able to sign in
	// as an administrator, load the login page's assets, and let probes and
	// crawlers read the health and SEO files.
	Open Kind = iota
	// Protocol paths are the game-facing surfaces (Yggdrasil, texture/avatar
	// serving, CustomSkinAPI). They stay up unless maintenance_block_protocols
	// is on, so players can keep joining servers while the site is frozen.
	Protocol
	// Blocked paths are everything else: only administrators reach them.
	Blocked
)

// State is the snapshot of the three maintenance options.
type State struct {
	Enabled        bool
	BlockProtocols bool
	Message        string
}

// OptionSource is the store surface the gate needs (the options table).
type OptionSource interface {
	GetOption(ctx context.Context, key string) (string, bool, error)
}

// Gate reads the maintenance options and enforces them around a handler.
type Gate struct {
	opts     OptionSource
	admin    func(*http.Request) bool
	siteName string
	now      func() time.Time
	ttl      time.Duration

	mu       sync.Mutex
	loadedAt time.Time
	state    State
}

// NewGate builds the gate. admin reports whether the request carries a
// signed-in administrator session; nil means nobody bypasses maintenance.
func NewGate(opts OptionSource, admin func(*http.Request) bool, siteName string) *Gate {
	return &Gate{opts: opts, admin: admin, siteName: siteName, now: time.Now, ttl: 2 * time.Second}
}

// State reads the maintenance options, cached for the TTL so every request
// does not pay three option lookups. The CLI writes the same options, so a
// toggle applies within the TTL.
func (g *Gate) State(ctx context.Context) State {
	now := g.now()
	g.mu.Lock()
	if !g.loadedAt.IsZero() && now.Sub(g.loadedAt) < g.ttl {
		st := g.state
		g.mu.Unlock()
		return st
	}
	g.mu.Unlock()

	v, _, err := g.opts.GetOption(ctx, "maintenance_enabled")
	if err != nil {
		// A failed option read must not flap the site open mid-maintenance:
		// keep the last known verdict and retry on the next request.
		g.mu.Lock()
		st := g.state
		g.mu.Unlock()
		return st
	}
	st := State{Enabled: Truthy(v)}
	if v, _, err := g.opts.GetOption(ctx, "maintenance_block_protocols"); err == nil {
		st.BlockProtocols = Truthy(v)
	}
	if v, _, err := g.opts.GetOption(ctx, "maintenance_message"); err == nil {
		st.Message = v
	}
	g.mu.Lock()
	g.state = st
	g.loadedAt = now
	g.mu.Unlock()
	return st
}

// Truthy folds the accepted boolean spellings of an option value.
func Truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// Wrap enforces maintenance for next.
func (g *Gate) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := g.State(r.Context())
		if !st.Enabled {
			next.ServeHTTP(w, r)
			return
		}
		kind := Classify(r.Method, r.URL.Path)
		if kind == Open {
			next.ServeHTTP(w, r)
			return
		}
		if g.admin != nil && g.admin(r) {
			next.ServeHTTP(w, r)
			return
		}
		if kind == Protocol && !st.BlockProtocols {
			next.ServeHTTP(w, r)
			return
		}
		g.deny(w, r, kind, st)
	})
}

// Classify sorts a request into Open, Protocol or Blocked.
func Classify(method, path string) Kind {
	p := cleanPath(path)
	if isOpen(method, p) {
		return Open
	}
	if isProtocol(p) {
		return Protocol
	}
	return Blocked
}

func cleanPath(path string) string {
	if path == "" {
		return "/"
	}
	for len(path) > 1 && strings.HasSuffix(path, "/") {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

var openStaticFiles = map[string]bool{
	"/favicon.ico":          true,
	"/favicon.svg":          true,
	"/apple-touch-icon.png": true,
	"/icon-192.png":         true,
	"/icon-512.png":         true,
	"/manifest.webmanifest": true,
	"/og-image.png":         true,
}

// isOpen answers whether everyone may reach p during maintenance.
func isOpen(method, p string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/theme-assets/") ||
			strings.HasPrefix(p, "/plugin-assets/") || openStaticFiles[p] {
			return true
		}
		// Health probes and crawler/verification files at the root: /healthz,
		// /metrics, /sitemap.xml, /robots.txt, /llms.txt and the IndexNow key
		// file (/<key>.txt).
		if p == "/healthz" || p == "/metrics" || p == "/sitemap.xml" {
			return true
		}
		if strings.HasSuffix(p, ".txt") && strings.Count(p, "/") == 1 {
			return true
		}
		switch p {
		case "/login", "/forgot-password", "/reset-password", "/email-verify":
			return true
		case "/api/v1/site-config", "/api/v1/plugins/ui", "/api/v1/me":
			return true
		}
	}
	switch {
	case p == "/api/v1/setup" || strings.HasPrefix(p, "/api/v1/setup/"):
		return true
	case p == "/api/v1/login" || strings.HasPrefix(p, "/api/v1/login/"):
		// /api/v1/login/2fa and /api/v1/login/passkey/* arrive with M3/M6.
		return true
	case p == "/api/v1/logout":
		return true
	case strings.HasPrefix(p, "/api/v1/password/"):
		return true
	case strings.HasPrefix(p, "/api/v1/email/"):
		return true
	case strings.HasPrefix(p, "/api/v1/auth/external/"):
		return true
	}
	return false
}

var protocolPrefixes = []string{
	"/api/yggdrasil", "/api/v1/oidc", "/api/union",
	"/usm", "/skin", "/cape", "/textures", "/avatar", "/preview", "/texture-render", "/api/public",
}

func isProtocol(p string) bool {
	for _, pre := range protocolPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	// CustomSkinAPI GET /{player}.json: exactly one root segment.
	return strings.HasPrefix(p, "/") && strings.Count(p, "/") == 1 && strings.HasSuffix(p, ".json")
}

func isYggdrasil(p string) bool {
	return p == "/api/yggdrasil" || strings.HasPrefix(p, "/api/yggdrasil/")
}

func (g *Gate) deny(w http.ResponseWriter, r *http.Request, kind Kind, st State) {
	lang := webi18n.ResolveLang(r)
	p := cleanPath(r.URL.Path)
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if kind == Protocol {
		if isYggdrasil(p) {
			// The Yggdrasil error body shape is frozen: launchers parse these two
			// keys and nothing else.
			h.Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":        "ForbiddenOperationException",
				"errorMessage": webi18n.T(lang, "maint.api"),
			})
			return
		}
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("Service Unavailable"))
		return
	}
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		h.Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":   i18n.MsgMaintenance,
			"code":    i18n.MsgMaintenance,
			"message": webi18n.T(lang, "maint.api"),
		})
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(g.page(lang, st))
}

type pageData struct {
	Lang        string
	SiteName    string
	Title       string
	Body        template.HTML
	GamesPaused string
	AdminLogin  string
	Refresh     string
}

var pageTmpl = template.Must(template.New("maintenance").Parse(maintenanceHTML))

func (g *Gate) page(lang string, st State) []byte {
	body := template.HTML(announce.Render(strings.TrimSpace(st.Message))) //nolint:gosec // announce.Render sanitises through bluemonday
	if body == "" {
		body = template.HTML(html.EscapeString(webi18n.T(lang, "maint.bodyDefault")))
	}
	data := pageData{
		Lang: lang, SiteName: g.siteName, Title: webi18n.T(lang, "maint.title"),
		Body: body, AdminLogin: webi18n.T(lang, "maint.adminLogin"), Refresh: webi18n.T(lang, "maint.refresh"),
	}
	if st.BlockProtocols {
		data.GamesPaused = webi18n.T(lang, "maint.gamesPaused")
	}
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, data); err != nil {
		return []byte("<!doctype html><meta charset=\"utf-8\"><meta http-equiv=\"refresh\" content=\"60\"><title>Maintenance</title><p>Service Unavailable</p>")
	}
	return buf.Bytes()
}

const maintenanceHTML = `<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<meta http-equiv="refresh" content="60">
<title>{{.Title}} · {{.SiteName}}</title>
<style>
:root { color-scheme: light dark; }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #f5f6f8; color: #1f2328; font-family: system-ui, -apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif; }
.card { max-width: 560px; margin: 24px; padding: 32px 36px; background: #fff; border: 1px solid #e2e5ea; border-radius: 14px; box-shadow: 0 8px 28px rgba(0, 0, 0, .06); }
h1 { margin: 0 0 12px; font-size: 1.5rem; }
.body { line-height: 1.7; overflow-wrap: anywhere; }
.body :first-child { margin-top: 0; }
.body :last-child { margin-bottom: 0; }
.note { margin-top: 16px; font-size: .92rem; opacity: .78; }
.refresh { margin-top: 20px; font-size: .8rem; opacity: .6; }
a { color: #2f5fd0; }
@media (prefers-color-scheme: dark) {
  body { background: #16181d; color: #e6e8eb; }
  .card { background: #1f2228; border-color: #2e323a; box-shadow: none; }
  a { color: #8fb0ff; }
}
</style>
</head>
<body>
<main class="card">
<h1>{{.Title}}</h1>
<div class="body">{{.Body}}</div>
{{if .GamesPaused}}<p class="note">{{.GamesPaused}}</p>{{end}}
<p class="note"><a href="/login">{{.AdminLogin}}</a></p>
<p class="refresh">{{.Refresh}}</p>
</main>
</body>
</html>
`
