package maint

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type mapOpts map[string]string

func (m mapOpts) GetOption(_ context.Context, key string) (string, bool, error) {
	v, ok := m[key]
	return v, ok, nil
}

type countingOpts struct {
	m     mapOpts
	calls int
	fail  bool
}

func (c *countingOpts) GetOption(ctx context.Context, key string) (string, bool, error) {
	c.calls++
	if c.fail {
		return "", false, errors.New("option store down")
	}
	return c.m.GetOption(ctx, key)
}

func TestClassify(t *testing.T) {
	cases := []struct {
		method, path string
		want         Kind
	}{
		// pages and unknown paths: only admins during maintenance
		{"GET", "/", Blocked},
		{"GET", "/register", Blocked},
		{"GET", "/skinlib/12", Blocked},
		{"GET", "/user/dashboard", Blocked},
		{"GET", "/admin", Blocked},
		{"GET", "/ext/demo/page", Blocked},
		{"POST", "/login", Blocked},
		{"GET", "/api/admin/v1/status", Blocked},
		{"GET", "/api/plugins/demo/status", Blocked},
		{"POST", "/api/v1/register", Blocked},
		{"GET", "/api/v1/me/textures", Blocked},
		{"GET", "/api/v1/me/2fa/status", Blocked},
		{"DELETE", "/api/v1/me", Blocked},
		{"GET", "/api/v1/union/servers", Blocked}, // SPA user surface; /api/union/* is the hub protocol
		// open: sign-in shell, its assets and boot calls
		{"GET", "/login", Open},
		{"GET", "/login/", Open},
		{"GET", "/forgot-password", Open},
		{"GET", "/reset-password", Open},
		{"GET", "/email-verify", Open},
		{"GET", "/assets/index-abc.js", Open},
		{"GET", "/favicon.ico", Open},
		{"GET", "/theme-assets/default/v1/style.css", Open},
		{"GET", "/plugin-assets/demo/app.js", Open},
		{"GET", "/healthz", Open},
		{"GET", "/metrics", Open},
		{"GET", "/sitemap.xml", Open},
		{"GET", "/robots.txt", Open},
		{"GET", "/llms.txt", Open},
		{"GET", "/0123456789abcdef0123456789abcdef.txt", Open},
		{"GET", "/api/v1/setup/status", Open},
		{"POST", "/api/v1/setup", Open},
		{"GET", "/api/v1/site-config", Open},
		{"GET", "/api/v1/plugins/ui", Open},
		{"GET", "/api/v1/me", Open},
		{"POST", "/api/v1/login", Open},
		{"POST", "/api/v1/login/2fa", Open},
		{"POST", "/api/v1/login/passkey/begin", Open},
		{"POST", "/api/v1/logout", Open},
		{"POST", "/api/v1/password/forgot", Open},
		{"POST", "/api/v1/password/reset", Open},
		{"POST", "/api/v1/email/verify", Open},
		{"POST", "/api/v1/email/confirm", Open},
		{"GET", "/api/v1/auth/external/demo/provider/start", Open},
		{"GET", "/api/v1/auth/external/demo/provider/callback", Open},
		// protocol: up unless maintenance_block_protocols
		{"GET", "/api/yggdrasil", Protocol},
		{"POST", "/api/yggdrasil/authserver/authenticate", Protocol},
		{"POST", "/api/v1/oidc/token", Protocol},
		{"GET", "/api/union/ping", Protocol},
		{"GET", "/usm/textures/abc", Protocol},
		{"GET", "/skin/abc", Protocol},
		{"GET", "/cape/abc", Protocol},
		{"GET", "/textures/abc", Protocol},
		{"GET", "/avatar/1", Protocol},
		{"GET", "/preview/hash/abc", Protocol},
		{"GET", "/texture-render/abc", Protocol},
		{"GET", "/api/public/skinlib", Protocol},
		{"GET", "/Steve.json", Protocol},
	}
	for _, c := range cases {
		if got := Classify(c.method, c.path); got != c.want {
			t.Errorf("Classify(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func do(g *Gate, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("next"))
	})
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	g.Wrap(next).ServeHTTP(w, req)
	return w
}

func TestWrapPassesWhenDisabled(t *testing.T) {
	g := NewGate(mapOpts{}, nil, "Skin")
	for _, target := range []string{"/", "/api/v1/login", "/api/yggdrasil"} {
		if w := do(g, "GET", target, nil); w.Code != http.StatusOK || w.Body.String() != "next" {
			t.Errorf("disabled gate blocked %s: %d %s", target, w.Code, w.Body.String())
		}
	}
}

func TestWrapBlocksAnonymousWithMaintenancePage(t *testing.T) {
	g := NewGate(mapOpts{
		"maintenance_enabled":         "1",
		"maintenance_message":         "**修数据中** <script>alert(1)</script>",
		"maintenance_block_protocols": "0",
	}, nil, "SkinSite")
	w := do(g, "GET", "/", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET / = %d, want 503", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content type = %q, want text/html", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	body := w.Body.String()
	for _, want := range []string{"SkinSite", "修数据中", "/login", `http-equiv="refresh"`, "管理员登录"} {
		if !strings.Contains(body, want) {
			t.Errorf("maintenance page missing %q", want)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "alert(1)") {
		t.Errorf("custom message was not sanitised: %s", body)
	}
	if strings.Contains(body, "游戏服务也暂停") {
		t.Errorf("games-paused note shown while protocols are up")
	}
}

func TestWrapMaintenancePageDefaultsAndLanguage(t *testing.T) {
	g := NewGate(mapOpts{"maintenance_enabled": "on", "maintenance_block_protocols": "yes"}, nil, "SkinSite")
	w := do(g, "GET", "/skinlib", map[string]string{"Accept-Language": "en-US,en;q=0.9"})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /skinlib = %d, want 503", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"Site under maintenance", "Please come back later", "Game services are paused", `lang="en"`} {
		if !strings.Contains(body, want) {
			t.Errorf("english maintenance page missing %q", want)
		}
	}
}

func TestWrapAPIBlockedReturnsEnvelope(t *testing.T) {
	g := NewGate(mapOpts{"maintenance_enabled": "1"}, nil, "Skin")
	for _, c := range []struct{ method, target string }{
		{"GET", "/api/v1/me/textures"},
		{"POST", "/api/plugins/demo/run"},
		{"GET", "/api/admin/v1/status"},
		{"POST", "/api/v1/register"},
	} {
		w := do(g, c.method, c.target, nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503", c.method, c.target, w.Code)
			continue
		}
		var env struct {
			Error   string `json:"error"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Errorf("%s %s: not JSON: %v (%s)", c.method, c.target, err, w.Body.String())
			continue
		}
		if env.Code != "maintenance.site" || env.Error != "maintenance.site" || env.Message == "" {
			t.Errorf("%s %s envelope = %+v", c.method, c.target, env)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s Cache-Control = %q", c.method, c.target, cc)
		}
	}
}

func TestWrapAllowsOpenPaths(t *testing.T) {
	g := NewGate(mapOpts{"maintenance_enabled": "1", "maintenance_block_protocols": "1"}, nil, "Skin")
	for _, c := range []struct{ method, target string }{
		{"GET", "/login"},
		{"GET", "/assets/app.js"},
		{"GET", "/api/v1/site-config"},
		{"GET", "/api/v1/me"},
		{"POST", "/api/v1/login"},
		{"POST", "/api/v1/password/forgot"},
		{"GET", "/healthz"},
		{"GET", "/robots.txt"},
	} {
		if w := do(g, c.method, c.target, nil); w.Code != http.StatusOK || w.Body.String() != "next" {
			t.Errorf("open path %s %s blocked: %d %s", c.method, c.target, w.Code, w.Body.String())
		}
	}
}

func TestWrapProtocolsFollowTheBlockSwitch(t *testing.T) {
	up := NewGate(mapOpts{"maintenance_enabled": "1", "maintenance_block_protocols": "0"}, nil, "Skin")
	for _, target := range []string{"/api/yggdrasil/sessionserver/session/minecraft/profile/x", "/textures/abc", "/Steve.json"} {
		if w := do(up, "GET", target, nil); w.Code != http.StatusOK {
			t.Errorf("protocol %s blocked with block_protocols off: %d", target, w.Code)
		}
	}

	down := NewGate(mapOpts{"maintenance_enabled": "1", "maintenance_block_protocols": "1"}, nil, "Skin")
	w := do(down, "POST", "/api/yggdrasil/authserver/authenticate", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("yggdrasil during blocked protocols = %d, want 503", w.Code)
	}
	var ygg map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &ygg); err != nil {
		t.Fatalf("yggdrasil 503 is not JSON: %v (%s)", err, w.Body.String())
	}
	if len(ygg) != 2 || ygg["error"] != "ForbiddenOperationException" || ygg["errorMessage"] == "" {
		t.Errorf("yggdrasil 503 body = %v, want exactly {error, errorMessage}", ygg)
	}
	for _, target := range []string{"/textures/abc", "/Steve.json", "/api/v1/oidc/token", "/api/union/ping"} {
		w := do(down, "GET", target, nil)
		if w.Code != http.StatusServiceUnavailable || w.Body.String() != "Service Unavailable" {
			t.Errorf("protocol %s = %d %q, want plain 503", target, w.Code, w.Body.String())
		}
	}
}

func TestWrapLetsAdminsThrough(t *testing.T) {
	g := NewGate(mapOpts{"maintenance_enabled": "1", "maintenance_block_protocols": "1"}, func(r *http.Request) bool {
		c, err := r.Cookie("skin_session")
		return err == nil && c.Value == "admin-token"
	}, "Skin")
	for _, target := range []string{"/", "/admin", "/api/v1/me/textures", "/api/yggdrasil", "/textures/abc"} {
		w := do(g, "GET", target, map[string]string{"Cookie": "skin_session=admin-token"})
		if w.Code != http.StatusOK || w.Body.String() != "next" {
			t.Errorf("admin blocked on %s: %d %s", target, w.Code, w.Body.String())
		}
		w = do(g, "GET", target, map[string]string{"Cookie": "skin_session=someone-else"})
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("non-admin passed %s with status %d", target, w.Code)
		}
	}
}

func TestStateCachesAndKeepsLastVerdict(t *testing.T) {
	o := &countingOpts{m: mapOpts{"maintenance_enabled": "1", "maintenance_block_protocols": "0"}}
	g := NewGate(o, nil, "Skin")
	now := time.Unix(1000, 0)
	g.now = func() time.Time { return now }

	if st := g.State(context.Background()); !st.Enabled {
		t.Fatal("want enabled from options")
	}
	first := o.calls
	if first != 3 {
		t.Fatalf("first load read %d options, want 3", first)
	}
	o.m["maintenance_enabled"] = "0"
	if st := g.State(context.Background()); !st.Enabled {
		t.Fatal("cached state should stay enabled inside the TTL")
	}
	if o.calls != first {
		t.Fatalf("options read again inside the TTL (%d calls)", o.calls)
	}
	now = now.Add(3 * time.Second)
	if st := g.State(context.Background()); st.Enabled {
		t.Fatal("after the TTL the changed option must be picked up")
	}

	// A read failure keeps the last known verdict instead of opening the site.
	o.m["maintenance_enabled"] = "1"
	now = now.Add(3 * time.Second)
	o.fail = true
	if st := g.State(context.Background()); st.Enabled {
		t.Error("failed read must keep the last known (disabled) verdict")
	}
	o.fail = false
	now = now.Add(3 * time.Second)
	if st := g.State(context.Background()); !st.Enabled {
		t.Fatal("recovered read should report enabled")
	}
	o.fail = true
	now = now.Add(3 * time.Second)
	if st := g.State(context.Background()); !st.Enabled {
		t.Error("failed read after enabled must keep enabled")
	}
	o.fail = false
}
