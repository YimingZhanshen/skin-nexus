package webapi

// captcha_test.go — the M4 bot check at the three unauthenticated doors.
//
// Each subtest runs the real handler against the real SQLite store and a fake
// siteverify server (captcha.Endpoints swap). What is pinned:
//   - the four outcomes per door: missing token 400 captcha.required, rejected
//     token 403 captcha.failed, provider/config failure 503 captcha.unavailable
//     (fail-closed), verified token passes through;
//   - refusals happen before any write (no user row on a failed register) and
//     before the shared rate limiter / lockout boxes (failed captcha attempts
//     leave both untouched);
//   - site-config exposes the public captcha object only while enabled.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/captcha"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/store"
)

func captchaStore(t *testing.T) *store.Mysql {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "cap.db"), nil)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := migrate.ApplySQLDirTracked(m.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return m
}

func setCaptchaOpts(t *testing.T, m *store.Mysql, provider, siteKey, secret string) {
	t.Helper()
	for k, v := range map[string]string{
		"captcha_provider":   provider,
		"captcha_site_key":   siteKey,
		"captcha_secret_key": secret,
	} {
		if err := m.SetOption(context.Background(), k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
}

// fakeCaptchaEndpoint answers siteverify with one fixed JSON body for the
// duration of the calling (sub)test.
func fakeCaptchaEndpoint(t *testing.T, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	old, had := captcha.Endpoints[captcha.ProviderTurnstile]
	captcha.Endpoints[captcha.ProviderTurnstile] = srv.URL
	t.Cleanup(func() {
		if had {
			captcha.Endpoints[captcha.ProviderTurnstile] = old
		}
	})
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body.Code
}

func captchaPost(t *testing.T, h http.Handler, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Captcha-Response", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSiteConfigCaptchaVisibility(t *testing.T) {
	m := captchaStore(t)
	read := func() map[string]any {
		t.Helper()
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		w := httptest.NewRecorder()
		b.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/site-config", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("site-config: %d %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}

	if _, ok := read()["captcha"]; ok {
		t.Fatal("captcha must not be exposed while disabled")
	}
	// Half-filled (no keys) is still off.
	setCaptchaOpts(t, m, captcha.ProviderTurnstile, "", "")
	if _, ok := read()["captcha"]; ok {
		t.Fatal("captcha must not be exposed with missing keys")
	}
	setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
	c, ok := read()["captcha"].(map[string]any)
	if !ok {
		t.Fatal("captcha missing from site-config while enabled")
	}
	if c["provider"] != captcha.ProviderTurnstile || c["site_key"] != "site-key" || c["invisible"] != false {
		t.Errorf("captcha payload = %v", c)
	}
	if _, leaked := c["secret"]; leaked {
		t.Error("site-config leaked a secret field")
	}
	// Invisible is a reCAPTCHA-only flag.
	setCaptchaOpts(t, m, captcha.ProviderRecaptcha, "site-key", "secret-key")
	if err := m.SetOption(context.Background(), "captcha_recaptcha_invisible", "1"); err != nil {
		t.Fatal(err)
	}
	c, _ = read()["captcha"].(map[string]any)
	if c["provider"] != captcha.ProviderRecaptcha || c["invisible"] != true {
		t.Errorf("recaptcha invisible payload = %v", c)
	}
}

func TestRegisterCaptchaGate(t *testing.T) {
	const body = `{"email":"new@example.test","nickname":"newbie","password":"password123"}`

	t.Run("missing token", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
		fakeCaptchaEndpoint(t, `{"success":true,"hostname":"rig.test"}`)
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "")
		if rec.Code != http.StatusBadRequest || codeOf(t, rec) != i18n.MsgCaptchaRequired {
			t.Fatalf("missing token: %d %s", rec.Code, rec.Body.String())
		}
		if n := userCount(t, m); n != 0 {
			t.Errorf("user rows after refused register = %d", n)
		}
	})

	t.Run("rejected token", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
		fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-response"]}`)
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "bad-token")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != i18n.MsgCaptchaFailed {
			t.Fatalf("rejected token: %d %s", rec.Code, rec.Body.String())
		}
		if n := userCount(t, m); n != 0 {
			t.Errorf("user rows after failed captcha = %d", n)
		}
	})

	t.Run("provider unavailable is fail-closed", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
		fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-secret"]}`)
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "some-token")
		if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != i18n.MsgCaptchaUnavailable {
			t.Fatalf("unavailable: %d %s", rec.Code, rec.Body.String())
		}
		if n := userCount(t, m); n != 0 {
			t.Errorf("user rows after unavailable captcha = %d", n)
		}
	})

	t.Run("verified token registers", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
		fakeCaptchaEndpoint(t, `{"success":true,"hostname":"rig.test"}`)
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "good-token")
		if rec.Code != http.StatusCreated {
			t.Fatalf("verified token: %d %s", rec.Code, rec.Body.String())
		}
		if n := userCount(t, m); n != 1 {
			t.Errorf("user rows after verified register = %d, want 1", n)
		}
	})

	t.Run("hostname mismatch is rejected", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
		fakeCaptchaEndpoint(t, `{"success":true,"hostname":"other.test"}`)
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "good-token")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != i18n.MsgCaptchaFailed {
			t.Fatalf("hostname mismatch: %d %s", rec.Code, rec.Body.String())
		}
		if n := userCount(t, m); n != 0 {
			t.Errorf("user rows after hostname mismatch = %d", n)
		}
	})

	t.Run("half-configured captcha behaves as off", func(t *testing.T) {
		m := captchaStore(t)
		setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "")
		b := &Backend{Store: m, BaseURL: "http://rig.test"}
		rec := captchaPost(t, b.Handler(), "/api/v1/register", body, "")
		if rec.Code != http.StatusCreated {
			t.Fatalf("half-configured captcha blocked register: %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestLoginCaptchaDoesNotTouchLimiterOrLockout(t *testing.T) {
	m := captchaStore(t)
	setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
	lim := ratelimit.New(1, time.Minute, 2, time.Minute)
	b := &Backend{Store: m, BaseURL: "http://rig.test", Limiter: lim}
	h := b.Handler()
	const loginBody = `{"identifier":"alice","password":"wrong-password"}`

	// Three rejected tokens: each answers 403 captcha.failed.
	fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-response"]}`)
	for i := 0; i < 3; i++ {
		rec := captchaPost(t, h, "/api/v1/login", loginBody, "bad-token")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != i18n.MsgCaptchaFailed {
			t.Fatalf("attempt %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	// Neither the per-IP window (limit 1) nor the identifier failure box moved.
	if lim.Locked("id:alice") {
		t.Fatal("failed captcha attempts counted toward the password lockout")
	}

	// A missing token answers 400 and leaves the same state.
	rec := captchaPost(t, h, "/api/v1/login", loginBody, "")
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != i18n.MsgCaptchaRequired {
		t.Fatalf("missing token: %d %s", rec.Code, rec.Body.String())
	}
	if lim.Locked("id:alice") {
		t.Fatal("missing captcha counted toward the password lockout")
	}

	// With the provider rejecting its own secret the door fails closed (503)
	// and still does not consume the window.
	fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-secret"]}`)
	rec = captchaPost(t, h, "/api/v1/login", loginBody, "any-token")
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != i18n.MsgCaptchaUnavailable {
		t.Fatalf("unavailable: %d %s", rec.Code, rec.Body.String())
	}
	if lim.Locked("id:alice") {
		t.Fatal("unavailable captcha counted toward the password lockout")
	}

	// The single sliding-window slot is still free: a verified token reaches
	// the credential check (401, not 429).
	fakeCaptchaEndpoint(t, `{"success":true,"hostname":"rig.test"}`)
	rec = captchaPost(t, h, "/api/v1/login", loginBody, "good-token")
	if rec.Code != http.StatusUnauthorized || codeOf(t, rec) != i18n.MsgCredentials {
		t.Fatalf("verified token must reach the credential check: %d %s", rec.Code, rec.Body.String())
	}
	// The real wrong-password attempt is the first to count: one failure under
	// a limit of two leaves the box unlocked, and one more locks it (sanity
	// that the box reads what Fail writes).
	if lim.Locked("id:alice") {
		t.Fatal("one real password failure locked an account with limit 2 — earlier captcha refusals must have counted")
	}
	lim.Fail("id:alice")
	if !lim.Locked("id:alice") {
		t.Fatal("lockout box did not lock after reaching the limit")
	}
}

func TestForgotPasswordCaptchaGate(t *testing.T) {
	m := captchaStore(t)
	setCaptchaOpts(t, m, captcha.ProviderTurnstile, "site-key", "secret-key")
	lim := ratelimit.New(1, time.Minute, 2, time.Minute)
	b := &Backend{Store: m, BaseURL: "http://rig.test", Limiter: lim}
	h := b.Handler()
	const forgotBody = `{"email":"player@example.test"}`

	// Bad email format is refused before the captcha (400 auth.email_invalid).
	rec := captchaPost(t, h, "/api/v1/password/forgot", `{"email":"not-an-email"}`, "")
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != i18n.MsgEmailInvalid {
		t.Fatalf("invalid email: %d %s", rec.Code, rec.Body.String())
	}

	fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-response"]}`)
	rec = captchaPost(t, h, "/api/v1/password/forgot", forgotBody, "bad-token")
	if rec.Code != http.StatusForbidden || codeOf(t, rec) != i18n.MsgCaptchaFailed {
		t.Fatalf("failed captcha: %d %s", rec.Code, rec.Body.String())
	}
	rec = captchaPost(t, h, "/api/v1/password/forgot", forgotBody, "")
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != i18n.MsgCaptchaRequired {
		t.Fatalf("missing captcha: %d %s", rec.Code, rec.Body.String())
	}

	// Verified token proceeds to the mail-config check (503 mail.not_configured
	// here: no SMTP options in this fixture) — not 429, so neither refused
	// attempt consumed the per-IP window.
	fakeCaptchaEndpoint(t, `{"success":true,"hostname":"rig.test"}`)
	rec = captchaPost(t, h, "/api/v1/password/forgot", forgotBody, "good-token")
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != i18n.MsgMailNotConfigured {
		t.Fatalf("verified captcha must reach the mail check: %d %s", rec.Code, rec.Body.String())
	}
}
