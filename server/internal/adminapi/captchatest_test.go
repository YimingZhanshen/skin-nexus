package adminapi

// captchatest_test.go — the M4 settings-panel captcha self-test and the four
// captcha settings knobs (whitelist, validation, secret masking).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/captcha"
	"skin-nexus/server/internal/i18n"
)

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

type captchaTestResp struct {
	OK           bool   `json:"ok"`
	Category     string `json:"category"`
	ProviderCode string `json:"provider_code"`
	Hostname     string `json:"hostname"`
	Code         string `json:"code"`
}

func postCaptchaTest(t *testing.T, h http.Handler, body string, cookie *http.Cookie) (*httptest.ResponseRecorder, captchaTestResp) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/captcha/test", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.Header.Set("Origin", "http://"+req.Host)
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out captchaTestResp
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestCaptchaSettingsValidationAndMasking(t *testing.T) {
	b := newDiagBackend(t)
	// main injects the captcha defaults map; mirror that so the list shows the
	// real fallback values.
	b.SettingsDefaults = captcha.Defaults
	put := func(key, value string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/api/admin/v1/settings",
			strings.NewReader(`{"key":"`+key+`","value":"`+value+`"}`))
		b.handleSettingsPut(rec, r)
		return rec
	}

	if rec := put("captcha_provider", "bogus"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), i18n.MsgInvalidValue) {
		t.Fatalf("bad provider: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range []string{"none", "turnstile", "hcaptcha", "recaptcha"} {
		if rec := put("captcha_provider", p); rec.Code != http.StatusOK {
			t.Fatalf("provider %q: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if rec := put("captcha_provider", "turnstile"); rec.Code != http.StatusOK {
		t.Fatalf("set turnstile: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("captcha_site_key", "site-key"); rec.Code != http.StatusOK {
		t.Fatalf("site key: %d %s", rec.Code, rec.Body.String())
	}
	long := strings.Repeat("x", 256)
	if rec := put("captcha_site_key", long); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), i18n.MsgTooLong) {
		t.Fatalf("oversized site key: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("captcha_secret_key", long); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), i18n.MsgTooLong) {
		t.Fatalf("oversized secret: %d %s", rec.Code, rec.Body.String())
	}

	// Secret is write-only: the PUT echo and the GET list never carry the value,
	// and the audit row stores "<redacted>".
	rec := put("captcha_secret_key", "super-secret-captcha-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("secret put: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-captcha-key") {
		t.Errorf("PUT response echoed the secret: %s", rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), `"value":"super`) {
		t.Errorf("PUT response leaked the secret value")
	}
	w := httptest.NewRecorder()
	b.handleSettingsGet(w, httptest.NewRequest(http.MethodGet, "/api/admin/v1/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("get settings: %d", w.Code)
	}
	var list struct {
		Settings []settingMeta `json:"settings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	seen := map[string]settingMeta{}
	for _, s := range list.Settings {
		seen[s.Key] = s
	}
	for _, k := range []string{"captcha_provider", "captcha_site_key", "captcha_secret_key", "captcha_recaptcha_invisible"} {
		if _, ok := seen[k]; !ok {
			t.Errorf("settings list missing %s", k)
		}
	}
	if s := seen["captcha_secret_key"]; !s.Secret || !s.Set || s.Value != "" || s.Default != "" || s.Group != "captcha" {
		t.Errorf("captcha_secret_key meta = %+v", s)
	}
	if s := seen["captcha_site_key"]; s.Secret || s.Value != "site-key" || s.Group != "captcha" {
		t.Errorf("captcha_site_key meta = %+v", s)
	}
	if s := seen["captcha_recaptcha_invisible"]; s.Value != "0" {
		t.Errorf("captcha_recaptcha_invisible default = %+v", s)
	}
	var detail string
	if err := b.Store.DB().QueryRow(
		`SELECT detail FROM audit_log WHERE action = 'settings_update' ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail, "super-secret-captcha-key") {
		t.Errorf("audit detail leaked the secret: %s", detail)
	}
	if !strings.Contains(detail, "redacted") || !strings.Contains(detail, "captcha_secret_key") {
		t.Errorf("audit detail = %s, want key + redacted marker", detail)
	}
}

func TestCaptchaTestEndpoint(t *testing.T) {
	b := newDiagBackend(t)
	b.BaseURL = "http://rig.test"
	ctx := context.Background()
	uid, err := b.Store.CreateUserAdmin(ctx, "captcha-admin@example.test", "CaptchaAdmin", "hash", 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Store.CreateSession(ctx, "captcha-admin-session", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: sessionCookieName, Value: "captcha-admin-session"}
	h := b.Handler()

	// Not configured yet: refused before any network call.
	rec, out := postCaptchaTest(t, h, `{"token":"tok"}`, cookie)
	if rec.Code != http.StatusConflict || out.Code != i18n.MsgCaptchaNotConfigured {
		t.Fatalf("not configured: %d %s", rec.Code, rec.Body.String())
	}

	// Save settings through the real settings route (also proves the session +
	// origin gate path a panel click takes).
	for k, v := range map[string]string{
		"captcha_provider":   "turnstile",
		"captcha_site_key":   "site-key",
		"captcha_secret_key": "secret-key",
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/admin/v1/settings",
			strings.NewReader(`{"key":"`+k+`","value":"`+v+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+req.Host)
		req.AddCookie(cookie)
		putRec := httptest.NewRecorder()
		h.ServeHTTP(putRec, req)
		if putRec.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", k, putRec.Code, putRec.Body.String())
		}
	}

	// Missing token is a 400 with its code.
	rec, out = postCaptchaTest(t, h, `{"token":"  "}`, cookie)
	if rec.Code != http.StatusBadRequest || out.Code != i18n.MsgCaptchaRequired {
		t.Fatalf("missing token: %d %s", rec.Code, rec.Body.String())
	}

	var auditBefore int
	if err := b.Store.DB().QueryRow(`SELECT COUNT(*) FROM audit_log`).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}

	// Verified token.
	fakeCaptchaEndpoint(t, `{"success":true,"hostname":"rig.test"}`)
	rec, out = postCaptchaTest(t, h, `{"token":"good"}`, cookie)
	if rec.Code != http.StatusOK || !out.OK || out.Category != "ok" || out.Hostname != "rig.test" {
		t.Fatalf("ok case: %d %s", rec.Code, rec.Body.String())
	}

	// Rejected token: 200 with ok=false and the provider's code.
	fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-response"]}`)
	rec, out = postCaptchaTest(t, h, `{"token":"bad"}`, cookie)
	if rec.Code != http.StatusOK || out.OK || out.Category != "failed" || out.ProviderCode != "invalid-input-response" {
		t.Fatalf("failed case: %d %s", rec.Code, rec.Body.String())
	}

	// Hostname mismatch: failed with the local marker and the reported hostname.
	fakeCaptchaEndpoint(t, `{"success":true,"hostname":"other.test"}`)
	rec, out = postCaptchaTest(t, h, `{"token":"good"}`, cookie)
	if rec.Code != http.StatusOK || out.OK || out.Category != "failed" || out.ProviderCode != "hostname-mismatch" || out.Hostname != "other.test" {
		t.Fatalf("hostname mismatch: %d %s", rec.Code, rec.Body.String())
	}

	// Wrong secret is unavailable with the provider's configuration code.
	fakeCaptchaEndpoint(t, `{"success":false,"error-codes":["invalid-input-secret"]}`)
	rec, out = postCaptchaTest(t, h, `{"token":"good"}`, cookie)
	if rec.Code != http.StatusOK || out.OK || out.Category != "unavailable" || out.ProviderCode != "invalid-input-secret" {
		t.Fatalf("unavailable case: %d %s", rec.Code, rec.Body.String())
	}

	// Diagnostic only: no audit rows added by any test call.
	var auditAfter int
	if err := b.Store.DB().QueryRow(`SELECT COUNT(*) FROM audit_log`).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore {
		t.Errorf("captcha test wrote %d audit row(s), want none", auditAfter-auditBefore)
	}
}

func TestCaptchaTestRouteRequiresAdminAuth(t *testing.T) {
	b := newDiagBackend(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/captcha/test", strings.NewReader(`{"token":"x"}`))
	b.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous captcha test = %d %s, want 401/403", rec.Code, rec.Body.String())
	}
}
