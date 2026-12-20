package webapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
)

type extOptionState struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *extOptionState) GetOption(_ context.Context, k string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[k]
	return v, ok, nil
}

func (s *extOptionState) SetOption(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
	return nil
}

const extTestManifest = `{
  "name": "sso",
  "version": "1.0.0",
  "hookApi": 2,
  "entrypoint": "index.js",
  "permissions": ["login:provider"],
  "login": {"providers": [{"id": "acme", "label": "Acme SSO"}, {"id": "local", "label": "Local Dev"}]}
}`

const extTestScript = `
skin.login.provider("acme", {
  authorize: function (input) {
    if (input.intent === "link") {
      return "https://idp.example.com/authorize?state=" + input.state + "&redirect_uri=" + encodeURIComponent(input.redirectUri) + "&code_challenge=" + input.codeChallenge + "&code_challenge_method=" + input.codeChallengeMethod + "&intent=" + input.intent;
    }
    return "https://idp.example.com/authorize?state=" + input.state + "&redirect_uri=" + encodeURIComponent(input.redirectUri) + "&code_challenge=" + input.codeChallenge + "&code_challenge_method=" + input.codeChallengeMethod + "&intent=" + input.intent;
  },
  exchange: function (input) {
    if (input.code === "throw") throw new Error("boom");
    if (input.code === "string") return "nope";
    return JSON.parse(input.code);
  }
});
skin.login.provider("local", {
  authorize: function (input) { return "http://localhost:9000/auth?state=" + input.state; },
  exchange: function (input) { return { subject: "local-sub", email: "local@example.com", emailVerified: false, displayName: "Local" }; }
});
`

type extFixture struct {
	b     *Backend
	m     *store.Mysql
	pm    *plugin.Manager
	root  string
	gate  bool
	deny  string
	mu    sync.Mutex
	lastA map[string]any
	lastE map[string]any
}

func newExtFixtureWith(t *testing.T, manifest, script string) *extFixture {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "ext.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := migrate.ApplySQLDirTracked(m.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "account-secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	m.SetAccountSecrets(box)
	siteurl.Set("https://skin.test")

	root := t.TempDir()
	dir := filepath.Join(root, "sso")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	pm := plugin.NewHost(plugin.RuntimeConfig{
		Dir: root, HostVersion: "0.9.0", State: &extOptionState{m: map[string]string{}},
		PurgeExternalLogin: m.DeleteExternalLoginByPlugin,
	})
	t.Cleanup(func() { _ = pm.Close() })
	if err := pm.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := pm.Enable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
	fx := &extFixture{b: &Backend{Store: m, SiteName: "TestSite", MaxChars: 3, BaseURL: "https://skin.test"}, m: m, pm: pm, root: root}
	fx.b.ExternalProviders = pm.ExternalProviders
	fx.b.CallExternalAuthorize = func(ctx context.Context, pl, pr string, input map[string]any) (string, error) {
		fx.mu.Lock()
		fx.lastA = cloneMap(input)
		fx.mu.Unlock()
		return pm.CallExternalAuthorize(ctx, pl, pr, input)
	}
	fx.b.CallExternalExchange = func(ctx context.Context, pl, pr string, input map[string]any) (map[string]any, error) {
		fx.mu.Lock()
		fx.lastE = cloneMap(input)
		fx.mu.Unlock()
		return pm.CallExternalExchange(ctx, pl, pr, input)
	}
	fx.b.VerificationEnabled = func(context.Context) bool { return fx.gate }
	fx.b.CheckGuard = func(_ context.Context, kind string, _ plugin.EventPayload) error {
		if fx.deny != "" && fx.deny == kind {
			return errors.New("denied by test guard")
		}
		return nil
	}
	return fx
}

func newExtFixture(t *testing.T) *extFixture {
	t.Helper()
	return newExtFixtureWith(t, extTestManifest, extTestScript)
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (fx *extFixture) lastAuthorize() map[string]any {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.lastA
}

func (fx *extFixture) lastExchange() map[string]any {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.lastE
}

func (fx *extFixture) do(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, "http://skin.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "http://skin.test"+path, nil)
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", "https://skin.test")
	}
	r.RemoteAddr = "198.51.100.7:5555"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	fx.b.Handler().ServeHTTP(rec, r)
	return rec
}

func respClearedCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.MaxAge < 0 {
			return c
		}
	}
	return nil
}

func (fx *extFixture) start(t *testing.T, intent, next string, cookies ...*http.Cookie) (state string, stateCookie *http.Cookie, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := fmt.Sprintf(`{"intent":%q,"next":%q}`, intent, next)
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", body, cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("start(%s) = %d %s", intent, rec.Code, rec.Body.String())
	}
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("start body: %v (%s)", err, rec.Body.String())
	}
	u, err := url.Parse(out.RedirectURL)
	if err != nil {
		t.Fatalf("redirect_url: %v", err)
	}
	state = u.Query().Get("state")
	stateCookie = respCookie(rec, extStateCookie)
	if state == "" || stateCookie == nil || stateCookie.Value != state {
		t.Fatalf("state/cookie mismatch: state=%q cookie=%+v", state, stateCookie)
	}
	return state, stateCookie, rec
}

func (fx *extFixture) callback(pluginName, provider, code, state string, stateCookie *http.Cookie, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	if code != "" {
		q.Set("code", code)
	}
	path := "/api/v1/auth/external/" + pluginName + "/" + provider + "/callback"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	all := make([]*http.Cookie, 0, len(cookies)+1)
	if stateCookie != nil {
		all = append(all, stateCookie)
	}
	all = append(all, cookies...)
	return fx.do(http.MethodGet, path, "", all...)
}

func (fx *extFixture) callbackAcme(code, state string, stateCookie *http.Cookie, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return fx.callback("sso", "acme", code, state, stateCookie, cookies...)
}

func extIdentityCode(t *testing.T, subject, email string, verified bool, display string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"subject": subject, "email": email, "emailVerified": verified, "displayName": display,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func expectRedirect(t *testing.T, rec *httptest.ResponseRecorder, wantLoc string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("callback status = %d body=%s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != wantLoc {
		t.Fatalf("Location = %q, want %q", loc, wantLoc)
	}
	if respClearedCookie(rec, extStateCookie) == nil {
		t.Fatalf("state cookie was not cleared (Set-Cookie %v)", rec.Header().Values("Set-Cookie"))
	}
}

func expectExtError(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()
	expectRedirect(t, rec, "/login?ext_error="+url.QueryEscape(code))
}

func TestExternalLoginStartValidation(t *testing.T) {
	fx := newExtFixture(t)

	// site-config advertises enabled providers.
	rec := fx.do(http.MethodGet, "/api/v1/site-config", "")
	if rec.Code != 200 {
		t.Fatalf("site-config = %d", rec.Code)
	}
	var conf struct {
		Providers []plugin.ExternalProvider `json:"external_providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conf); err != nil {
		t.Fatal(err)
	}
	if len(conf.Providers) != 2 || conf.Providers[0].Plugin != "sso" || conf.Providers[0].Provider != "acme" || conf.Providers[0].Label != "Acme SSO" {
		t.Fatalf("external_providers = %+v", conf.Providers)
	}

	// Unknown provider → 404 external.provider_unknown.
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/nope/start", `{"intent":"login"}`)
	if rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgExternalProviderUnknown {
		t.Fatalf("unknown provider = %d %s", rec.Code, rec.Body.String())
	}
	// Cross-origin evidence is refused.
	body := strings.NewReader(`{"intent":"login"}`)
	r := httptest.NewRequest(http.MethodPost, "http://skin.test/api/v1/auth/external/sso/acme/start", body)
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	fx.b.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || respErrorCode(t, w) != i18n.MsgOriginMismatch {
		t.Fatalf("cross-origin start = %d %s", w.Code, w.Body.String())
	}
	// Unknown intent → 400.
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"steal"}`)
	if rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgInvalidValue {
		t.Fatalf("bad intent = %d %s", rec.Code, rec.Body.String())
	}

	// Login start returns a well-formed authorize URL and PKCE pair.
	state, cookie, srec := fx.start(t, "login", "/user/closet")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(state) {
		t.Fatalf("state shape = %q", state)
	}
	if cookie.Path != extStateCookiePath || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 600 {
		t.Fatalf("state cookie attrs = %+v", cookie)
	}
	if cookie.Secure {
		t.Fatal("plain http request must not set Secure cookie")
	}
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	_ = json.Unmarshal(srec.Body.Bytes(), &out)
	u, _ := url.Parse(out.RedirectURL)
	if u.Scheme != "https" || u.Host != "idp.example.com" {
		t.Fatalf("redirect_url = %q", out.RedirectURL)
	}
	q := u.Query()
	if q.Get("state") != state || q.Get("code_challenge_method") != "S256" || q.Get("intent") != "login" {
		t.Fatalf("authorize query = %v", q)
	}
	if q.Get("redirect_uri") != "https://skin.test/api/v1/auth/external/sso/acme/callback" {
		t.Fatalf("redirect_uri = %q", q.Get("redirect_uri"))
	}
	challenge := q.Get("code_challenge")
	if len(challenge) != 43 {
		t.Fatalf("code_challenge length = %d", len(challenge))
	}
	authIn := fx.lastAuthorize()
	if authIn["state"] != state || authIn["codeChallenge"] != challenge || authIn["codeChallengeMethod"] != "S256" || authIn["intent"] != "login" {
		t.Fatalf("authorize input = %+v", authIn)
	}

	// The plugin's localhost http URL is accepted for local development.
	lrec := fx.do(http.MethodPost, "/api/v1/auth/external/sso/local/start", `{"intent":"login"}`)
	if lrec.Code != http.StatusOK || !strings.Contains(lrec.Body.String(), "http://localhost:9000/auth?state=") {
		t.Fatalf("local provider start = %d %s", lrec.Code, lrec.Body.String())
	}
	// A link intent without a session is refused.
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"link"}`)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgUnauthorized {
		t.Fatalf("link without session = %d %s", rec.Code, rec.Body.String())
	}

	// Disabling the plugin hides it everywhere.
	if err := fx.pm.Disable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
	rec = fx.do(http.MethodGet, "/api/v1/site-config", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &conf)
	if len(conf.Providers) != 0 {
		t.Fatalf("disabled plugin still advertised: %+v", conf.Providers)
	}
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"login"}`)
	if rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgExternalProviderUnknown {
		t.Fatalf("start after disable = %d %s", rec.Code, rec.Body.String())
	}
}

func TestExternalLoginInvalidAuthorizeURLs(t *testing.T) {
	for _, target := range []string{"http://evil.example/auth", "javascript:alert(1)", "ftp://idp.example.com/x", ""} {
		script := `skin.login.provider("acme", { authorize: function () { return ` + fmt.Sprintf("%q", target) + `; }, exchange: function () { return {}; } });`
		manifest := `{"name":"sso","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["login:provider"],"login":{"providers":[{"id":"acme","label":"Acme SSO"}]}}`
		fx := newExtFixtureWith(t, manifest, script)
		rec := fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"login"}`)
		if rec.Code != http.StatusBadGateway || respErrorCode(t, rec) != i18n.MsgExternalFailed {
			t.Fatalf("target %q = %d %s", target, rec.Code, rec.Body.String())
		}
	}
}

func TestExternalCallbackStateAndExchangeFailures(t *testing.T) {
	fx := newExtFixture(t)
	state, cookie, _ := fx.start(t, "login", "/")

	// Provider-side cancellation.
	rec := fx.do(http.MethodGet, "/api/v1/auth/external/sso/acme/callback?error=access_denied", "")
	expectExtError(t, rec, i18n.MsgExternalCancelled)

	// Missing / mismatched state cookie.
	rec = fx.callbackAcme("x", state, nil)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)
	wrong := &http.Cookie{Name: extStateCookie, Value: strings.Repeat("0", 64)}
	rec = fx.callbackAcme("x", state, wrong)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)
	// That invalid attempt must NOT have consumed the state: a matching retry reaches exchange.
	rec = fx.callbackAcme("throw", state, cookie)
	expectExtError(t, rec, i18n.MsgExternalFailed)
	// The exchange failure DID consume the state (single use).
	rec = fx.callbackAcme(extIdentityCode(t, "sub-x", "x@example.com", true, "X"), state, cookie)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)

	// Provider binding a code from another plugin/provider path is rejected.
	state2, cookie2, _ := fx.start(t, "login", "/")
	rec = fx.callback("sso", "local", "{}", state2, cookie2)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)
	// Missing code after a valid state is a provider failure.
	state3, cookie3, _ := fx.start(t, "login", "/")
	rec = fx.callbackAcme("", state3, cookie3)
	expectExtError(t, rec, i18n.MsgExternalFailed)
	// Non-object exchange return.
	state4, cookie4, _ := fx.start(t, "login", "/")
	rec = fx.callbackAcme("string", state4, cookie4)
	expectExtError(t, rec, i18n.MsgExternalFailed)

	// Identity validation.
	for name, code := range map[string]string{
		"missing subject": `{"email":"a@example.com","emailVerified":true}`,
		"space subject":   extIdentityCode(t, "bad subject", "a@example.com", true, "A"),
		"non-ascii":       extIdentityCode(t, "süß", "a@example.com", true, "A"),
		"long subject":    extIdentityCode(t, strings.Repeat("a", 256), "a@example.com", true, "A"),
	} {
		st, ck, _ := fx.start(t, "login", "/")
		rec = fx.callbackAcme(code, st, ck)
		if rec.Header().Get("Location") != "/login?ext_error="+url.QueryEscape(i18n.MsgExternalIdentityInvalid) {
			t.Fatalf("%s: location = %q", name, rec.Header().Get("Location"))
		}
	}
	// Non-boolean emailVerified and over-long displayName are invalid identities.
	for _, raw := range []string{
		`{"subject":"s1","email":"a@example.com","emailVerified":"yes"}`,
		`{"subject":"s1","displayName":"` + strings.Repeat("d", 256) + `"}`,
	} {
		st, ck, _ := fx.start(t, "login", "/")
		rec = fx.callbackAcme(raw, st, ck)
		expectExtError(t, rec, i18n.MsgExternalIdentityInvalid)
	}

	// Exchange error paths: provider disabled mid-flow → unavailable; JS throws → failed.
	st5, ck5, _ := fx.start(t, "login", "/")
	if err := fx.pm.Disable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
	rec = fx.callbackAcme(extIdentityCode(t, "sub-y", "y@example.com", true, "Y"), st5, ck5)
	expectExtError(t, rec, i18n.MsgExternalUnavailable)
	if err := fx.pm.Enable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
}

func TestExternalLoginFirstSignInAndRules(t *testing.T) {
	fx := newExtFixture(t)
	ctx := context.Background()

	// End-to-end with PKCE: verifier matches the challenge, redirect is safe.
	state, cookie, _ := fx.start(t, "login", "/user/closet")
	rec := fx.callbackAcme(extIdentityCode(t, "sub-1", "Ext@Example.COM ", true, "Alice"), state, cookie)
	expectRedirect(t, rec, "/user/closet")
	sess := respCookie(rec, sessionCookie)
	if sess == nil {
		t.Fatalf("no session cookie after external login (%v)", rec.Header().Values("Set-Cookie"))
	}
	exIn := fx.lastExchange()
	verifier, _ := exIn["codeVerifier"].(string)
	if len(verifier) < 43 || len(verifier) > 128 {
		t.Fatalf("codeVerifier length = %d", len(verifier))
	}
	sum := sha256.Sum256([]byte(verifier))
	authState := fx.lastAuthorize()
	var lastChallenge string
	// challenge recorded in authorize input of this start
	if c, ok := authState["codeChallenge"].(string); ok {
		lastChallenge = c
	}
	if lastChallenge == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != lastChallenge {
		t.Fatalf("PKCE S256 mismatch: verifier challenge != authorize input (%q)", lastChallenge)
	}
	if exIn["state"] != state || exIn["redirectUri"] != "https://skin.test/api/v1/auth/external/sso/acme/callback" {
		t.Fatalf("exchange input = %+v", exIn)
	}

	uid, err := fx.m.UserByIdentifier(ctx, "ext@example.com")
	if err != nil {
		t.Fatalf("user not created: %v", err)
	}
	if uid.Nickname != "Alice" || uid.EmailVerified != true {
		t.Fatalf("user = %+v", uid)
	}
	if algo, _ := fx.m.UserPasswordAlgo(ctx, uid.ID); algo != "none" {
		t.Fatalf("password_algo = %q", algo)
	}
	if usable, err := fx.m.PasswordUsable(ctx, uid.ID); err != nil || usable {
		t.Fatalf("PasswordUsable after external signup = %v err=%v", usable, err)
	}
	ident, ok, err := fx.m.ExternalIdentityBySubject(ctx, "sso", "acme", "sub-1")
	if err != nil || !ok || ident.UID != uid.ID || ident.Email != "ext@example.com" || !ident.EmailVerified ||
		ident.DisplayName != "Alice" || ident.LastLoginAt == nil {
		t.Fatalf("identity = %+v ok=%v err=%v", ident, ok, err)
	}
	if alert, err := fx.m.UserByIdentifier(ctx, "ext@example.com"); err != nil || alert.ID != uid.ID {
		t.Fatal(err)
	}

	// Session works on /me.
	rec = fx.do(http.MethodGet, "/api/v1/me", "", sess)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"nickname":"Alice"`) {
		t.Fatalf("me after external login = %d %s", rec.Code, rec.Body.String())
	}

	// Replaying the state never grants a second session.
	rec = fx.callbackAcme(extIdentityCode(t, "sub-1", "ext@example.com", true, "Alice"), state, cookie)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)
	if respCookie(rec, sessionCookie) != nil {
		t.Fatal("replayed state issued a session")
	}

	// Existing binding logs in again with a fresh state and ignores email conflicts.
	state2, cookie2, _ := fx.start(t, "login", "")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-1", "ext@example.com", true, "Alice"), state2, cookie2)
	expectRedirect(t, rec, "/")
	if respCookie(rec, sessionCookie) == nil {
		t.Fatal("existing binding login issued no session")
	}
	if n, _ := fx.m.CountUsers(ctx); n != 1 {
		t.Fatalf("re-login created extra users: %d", n)
	}

	// The passwordless account cannot password-login with any password (including empty).
	rec = fx.do(http.MethodPost, "/api/v1/login", `{"identifier":"ext@example.com","password":""}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty password login = %d %s", rec.Code, rec.Body.String())
	}
	rec = fx.do(http.MethodPost, "/api/v1/login", `{"identifier":"ext@example.com","password":"whatever"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("password login on none account = %d %s", rec.Code, rec.Body.String())
	}

	// Forgot-password reset sets a usable password on the none account.
	rawToken := strings.Repeat("ab", 32)
	sum2 := sha256.Sum256([]byte(rawToken))
	if err := fx.m.CreatePasswordResetToken(ctx, uid.ID, fmt.Sprintf("%x", sum2), 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	rec = fx.do(http.MethodPost, "/api/v1/password/reset", fmt.Sprintf(`{"token":%q,"password":"newpass123"}`, rawToken))
	if rec.Code != 200 {
		t.Fatalf("password reset = %d %s", rec.Code, rec.Body.String())
	}
	if usable, err := fx.m.PasswordUsable(ctx, uid.ID); err != nil || !usable {
		t.Fatalf("PasswordUsable after reset = %v err=%v", usable, err)
	}
	rec = fx.do(http.MethodPost, "/api/v1/login", `{"identifier":"ext@example.com","password":"newpass123"}`)
	if rec.Code != 200 || respCookie(rec, sessionCookie) == nil {
		t.Fatalf("password login after reset = %d %s", rec.Code, rec.Body.String())
	}

	// Unsafe next values collapse to "/".
	for _, bad := range []string{"//evil.example/x", "https://evil.example/", `/\evil.example`, "/ok\r\nX: 1"} {
		st, ck, _ := fx.start(t, "login", bad)
		rec = fx.callbackAcme(extIdentityCode(t, "sub-1", "ext@example.com", true, "Alice"), st, ck)
		expectRedirect(t, rec, "/")
	}

	// Invite required blocks first-time external registration.
	state3, cookie3, _ := fx.start(t, "login", "/")
	if err := fx.m.SetOption(ctx, "invite_required", "1"); err != nil {
		t.Fatal(err)
	}
	rec = fx.callbackAcme(extIdentityCode(t, "sub-inv", "inv@example.com", true, "Invited"), state3, cookie3)
	expectExtError(t, rec, i18n.MsgExternalInviteRequired)
	_ = fx.m.SetOption(ctx, "invite_required", "0")

	// Email is required for first-time registration; invalid emails count as absent.
	for _, badEmail := range []string{"", "not-an-email", strings.Repeat("a", 250) + "@x.com"} {
		st, ck, _ := fx.start(t, "login", "/")
		rec = fx.callbackAcme(extIdentityCode(t, "sub-nomail", badEmail, true, "NoMail"), st, ck)
		expectExtError(t, rec, i18n.MsgExternalEmailRequired)
	}

	// An email already owned by another account is a conflict — never auto-linked.
	hash, _ := auth.HashArgon2id("pw-for-taken")
	takenUID, err := fx.m.CreateUser(ctx, "taken@example.com", "TakenUser", hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	st, ck, _ := fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-taken", "TAKEN@example.com", true, "Taken"), st, ck)
	expectExtError(t, rec, i18n.MsgExternalEmailConflict)
	if _, ok, _ := fx.m.ExternalIdentityBySubject(ctx, "sso", "acme", "sub-taken"); ok {
		t.Fatal("conflicting email was auto-linked")
	}
	if n, _ := fx.m.CountIdentitiesByUser(ctx, takenUID); n != 0 {
		t.Fatalf("existing account gained a binding: %d", n)
	}

	// Per-IP registration cap (one prior external signup already came from this IP).
	if err := fx.m.SetOption(ctx, "regs_per_ip", "1"); err != nil {
		t.Fatal(err)
	}
	before, _ := fx.m.CountUsers(ctx)
	st, ck, _ = fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-cap", "cap@example.com", true, "Capped"), st, ck)
	expectExtError(t, rec, i18n.MsgExternalRegisterCapped)
	if after, _ := fx.m.CountUsers(ctx); after != before {
		t.Fatalf("capped registration created a user: %d -> %d", before, after)
	}
	_ = fx.m.SetOption(ctx, "regs_per_ip", "0")

	// Registration guard denial.
	fx.deny = "user.registration.check"
	st, ck, _ = fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-guard", "guard@example.com", true, "Guarded"), st, ck)
	expectExtError(t, rec, i18n.MsgExternalRegisterDenied)
	fx.deny = ""

	// Nickname fallback when displayName is not a valid site nickname, and
	// de-duplication when a valid one is already taken ("Alice").
	st, ck, _ = fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-nick", "nick@example.com", false, "x"), st, ck)
	expectRedirect(t, rec, "/")
	var nick string
	if err := fx.m.DB().QueryRow(`SELECT nickname FROM users WHERE email = ?`, "nick@example.com").Scan(&nick); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^ext_[0-9a-f]{8}$`).MatchString(nick) {
		t.Fatalf("fallback nickname = %q", nick)
	}
	st, ck, _ = fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "sub-nick2", "nick2@example.com", true, "Alice"), st, ck)
	expectRedirect(t, rec, "/")
	if err := fx.m.DB().QueryRow(`SELECT nickname FROM users WHERE email = ?`, "nick2@example.com").Scan(&nick); err != nil {
		t.Fatal(err)
	}
	if nick == "Alice" || !regexp.MustCompile(`^ext_[0-9a-f]{8}$`).MatchString(nick) {
		t.Fatalf("taken nickname not de-duplicated: %q", nick)
	}
	var verified int
	if err := fx.m.DB().QueryRow(`SELECT email_verified FROM users WHERE email = ?`, "nick2@example.com").Scan(&verified); err != nil || verified != 1 {
		t.Fatalf("email_verified = %d err=%v", verified, err)
	}
}

func TestExternalLoginBanAndLoginGuard(t *testing.T) {
	fx := newExtFixture(t)
	ctx := context.Background()
	hash, _ := auth.HashArgon2id("banpw12345")
	uid, err := fx.m.CreateUser(ctx, "ban@example.com", "BanUser", hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.m.InsertExternalIdentity(ctx, store.ExternalIdentity{UID: uid, Plugin: "sso", Provider: "acme", Subject: "ban-sub", Email: "ban@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := fx.m.SetUserPermission(ctx, uid, -1); err != nil {
		t.Fatal(err)
	}
	st, ck, _ := fx.start(t, "login", "/")
	rec := fx.callbackAcme(extIdentityCode(t, "ban-sub", "ban@example.com", true, "BanUser"), st, ck)
	expectExtError(t, rec, i18n.MsgAccountBanned)
	if respCookie(rec, sessionCookie) != nil {
		t.Fatal("banned user got a session")
	}
	if err := fx.m.SetUserPermission(ctx, uid, 0); err != nil {
		t.Fatal(err)
	}

	fx.deny = "auth.login.check"
	st, ck, _ = fx.start(t, "login", "/")
	rec = fx.callbackAcme(extIdentityCode(t, "ban-sub", "ban@example.com", true, "BanUser"), st, ck)
	expectExtError(t, rec, i18n.MsgGuardDenied)
	if respCookie(rec, sessionCookie) != nil {
		t.Fatal("guard-denied login got a session")
	}
	fx.deny = ""
}

func TestExternalLoginTwoFactorStep(t *testing.T) {
	fx := newExtFixture(t)
	ctx := context.Background()
	hash, _ := auth.HashArgon2id("totp-pass-123")
	uid, err := fx.m.CreateUser(ctx, "totp-ext@example.com", "TotpExt", hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.m.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := fx.m.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.m.InsertExternalIdentity(ctx, store.ExternalIdentity{UID: uid, Plugin: "sso", Provider: "acme", Subject: "totp-sub", Email: "totp-ext@example.com"}); err != nil {
		t.Fatal(err)
	}

	st, ck, _ := fx.start(t, "login", "/user/closet")
	rec := fx.callbackAcme(extIdentityCode(t, "totp-sub", "totp-ext@example.com", true, "TotpExt"), st, ck)
	expectRedirect(t, rec, "/login?twofa=1&next=%2Fuser%2Fcloset")
	if respCookie(rec, sessionCookie) != nil {
		t.Fatal("2FA account got a session before the second factor")
	}
	chal := respCookie(rec, twoFactorCookie)
	if chal == nil || chal.Path != twoFactorCookiePath || !chal.HttpOnly {
		t.Fatalf("2fa challenge cookie = %+v", chal)
	}
	// Complete the normal 2FA step: the session then belongs to the bound user.
	code, err := totp.CodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rec = fx.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, code), chal)
	if rec.Code != 200 {
		t.Fatalf("login/2fa = %d %s", rec.Code, rec.Body.String())
	}
	var logged struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &logged)
	if logged.ID != uid || respCookie(rec, sessionCookie) == nil {
		t.Fatalf("2fa completion = %s", rec.Body.String())
	}
	// Without a stored next the redirect omits the next query.
	st2, ck2, _ := fx.start(t, "login", "")
	rec = fx.callbackAcme(extIdentityCode(t, "totp-sub", "totp-ext@example.com", true, "TotpExt"), st2, ck2)
	expectRedirect(t, rec, "/login?twofa=1")
}

func TestExternalLinkUnlinkAndFreshAuth(t *testing.T) {
	fx := newExtFixture(t)
	ctx := context.Background()
	hash, _ := auth.HashArgon2id("alice-pass-1")
	aliceID, err := fx.m.CreateUser(ctx, "alice@example.com", "Alice", hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	rec := fx.do(http.MethodPost, "/api/v1/login", `{"identifier":"alice@example.com","password":"alice-pass-1"}`)
	if rec.Code != 200 {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	aliceSess := respCookie(rec, sessionCookie)
	if aliceSess == nil {
		t.Fatal("no session cookie")
	}

	// A stale session must re-enter its password before linking.
	if _, err := fx.m.DB().Exec(`UPDATE web_sessions SET last_auth_at = NULL WHERE user_id = ?`, aliceID); err != nil {
		t.Fatal(err)
	}
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"link"}`, aliceSess)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgReauthRequired {
		t.Fatalf("stale link start = %d %s", rec.Code, rec.Body.String())
	}
	rec = fx.do(http.MethodPost, "/api/v1/me/reauth", `{"password":"alice-pass-1"}`, aliceSess)
	if rec.Code != 200 {
		t.Fatalf("reauth = %d %s", rec.Code, rec.Body.String())
	}

	// Link round-trip.
	state, cookie, _ := fx.start(t, "link", "", aliceSess)
	if got := fx.lastAuthorize()["intent"]; got != "link" {
		t.Fatalf("authorize intent = %v", got)
	}
	rec = fx.callbackAcme(extIdentityCode(t, "alice-sub", "alice@example.com", true, "Alice"), state, cookie, aliceSess)
	expectRedirect(t, rec, "/user/profile?ext=linked")
	ident, ok, err := fx.m.ExternalIdentityBySubject(ctx, "sso", "acme", "alice-sub")
	if err != nil || !ok || ident.UID != aliceID {
		t.Fatalf("link identity = %+v ok=%v err=%v", ident, ok, err)
	}
	var n int
	if err := fx.m.DB().QueryRow(`SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = ? AND ref = ?`,
		aliceID, store.NotifSecurityExternalLinked, "Acme SSO").Scan(&n); err != nil || n != 1 {
		t.Fatalf("link notification = %d err=%v", n, err)
	}
	if err := fx.m.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = ?`, "external_identity_link").Scan(&n); err != nil || n != 1 {
		t.Fatalf("link audit = %d err=%v", n, err)
	}

	// Linking the same subject again is already_bound.
	state2, cookie2, _ := fx.start(t, "link", "", aliceSess)
	rec = fx.callbackAcme(extIdentityCode(t, "alice-sub", "alice@example.com", true, "Alice"), state2, cookie2, aliceSess)
	expectExtError(t, rec, i18n.MsgExternalAlreadyBound)
	// A second provider binding from the same provider is also already_bound.
	state3, cookie3, _ := fx.start(t, "link", "", aliceSess)
	rec = fx.callbackAcme(extIdentityCode(t, "alice-sub-2", "alice@example.com", true, "Alice"), state3, cookie3, aliceSess)
	expectExtError(t, rec, i18n.MsgExternalAlreadyBound)

	// A subject bound to someone else is bound_elsewhere.
	hashBob, _ := auth.HashArgon2id("bob-pass-123")
	bobID, err := fx.m.CreateUser(ctx, "bob@example.com", "Bob", hashBob, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.m.InsertExternalIdentity(ctx, store.ExternalIdentity{UID: bobID, Plugin: "sso", Provider: "acme", Subject: "bob-sub"}); err != nil {
		t.Fatal(err)
	}
	// Give alice a fresh session for the next link attempt (creation time is fresh already).
	state4, cookie4, _ := fx.start(t, "link", "", aliceSess)
	rec = fx.callbackAcme(extIdentityCode(t, "bob-sub", "bob@example.com", true, "Bob"), state4, cookie4, aliceSess)
	expectExtError(t, rec, i18n.MsgExternalBoundElsewhere)

	// A callback arriving with a different session than the state's uid is invalid.
	if _, err := fx.m.DB().Exec(`UPDATE web_sessions SET last_auth_at = NULL WHERE user_id = ?`, aliceID); err != nil {
		t.Fatal(err)
	}
	rec = fx.do(http.MethodPost, "/api/v1/me/reauth", `{"password":"alice-pass-1"}`, aliceSess)
	if rec.Code != 200 {
		t.Fatalf("reauth2 = %d %s", rec.Code, rec.Body.String())
	}
	rec = fx.do(http.MethodPost, "/api/v1/login", `{"identifier":"bob@example.com","password":"bob-pass-123"}`)
	bobSess := respCookie(rec, sessionCookie)
	state5, cookie5, _ := fx.start(t, "link", "", aliceSess)
	rec = fx.callbackAcme(extIdentityCode(t, "bob-sub", "bob@example.com", true, "Bob"), state5, cookie5, bobSess)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)

	// Listing + unlink.
	rec = fx.do(http.MethodGet, "/api/v1/me/external-identities", "", aliceSess)
	if rec.Code != 200 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0]["plugin"] != "sso" || list[0]["provider"] != "acme" || list[0]["label"] != "Acme SSO" ||
		list[0]["email"] != "alice@example.com" || list[0]["last_login_at"] != nil {
		t.Fatalf("identities = %+v", list)
	}
	idNum := int64(list[0]["id"].(float64))
	// Another account cannot delete it.
	rec = fx.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/external-identities/%d", idNum), "", bobSess)
	if rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgExternalIdentityNotFound {
		t.Fatalf("foreign unlink = %d %s", rec.Code, rec.Body.String())
	}
	rec = fx.do(http.MethodDelete, "/api/v1/me/external-identities/abc", "", aliceSess)
	if rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgBadID {
		t.Fatalf("bad id unlink = %d %s", rec.Code, rec.Body.String())
	}
	// Owner unlink succeeds because alice still has a password.
	rec = fx.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/external-identities/%d", idNum), "", aliceSess)
	if rec.Code != 200 {
		t.Fatalf("unlink = %d %s", rec.Code, rec.Body.String())
	}
	if _, ok, _ := fx.m.ExternalIdentityBySubject(ctx, "sso", "acme", "alice-sub"); ok {
		t.Fatal("identity survived unlink")
	}
	if err := fx.m.DB().QueryRow(`SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = ? AND ref = ?`,
		aliceID, store.NotifSecurityExternalUnlinked, "Acme SSO").Scan(&n); err != nil || n != 1 {
		t.Fatalf("unlink notification = %d err=%v", n, err)
	}
	// Second unlink → 404.
	rec = fx.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/external-identities/%d", idNum), "", aliceSess)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second unlink = %d %s", rec.Code, rec.Body.String())
	}

	// A passwordless external account cannot unlink its only way in.
	fx2 := newExtFixture(t)
	stA, ckA, _ := fx2.start(t, "login", "/")
	rec = fx2.callbackAcme(extIdentityCode(t, "solo-sub", "solo@example.com", true, "Solo"), stA, ckA)
	expectRedirect(t, rec, "/")
	soloSess := respCookie(rec, sessionCookie)
	if soloSess == nil {
		t.Fatal("solo account got no session")
	}
	rec = fx2.do(http.MethodGet, "/api/v1/me/external-identities", "", soloSess)
	var soloList []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &soloList)
	if len(soloList) != 1 {
		t.Fatalf("solo identities = %+v", soloList)
	}
	soloID := int64(soloList[0]["id"].(float64))
	rec = fx2.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/external-identities/%d", soloID), "", soloSess)
	if rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgExternalLastMethod {
		t.Fatalf("last method unlink = %d %s", rec.Code, rec.Body.String())
	}
	rec = fx2.do(http.MethodGet, "/api/v1/me/external-identities", "", soloSess)
	_ = json.Unmarshal(rec.Body.Bytes(), &soloList)
	if len(soloList) != 1 {
		t.Fatalf("last binding was removed despite 409: %+v", soloList)
	}
	// Disabling the plugin keeps the binding visible with a fallback label.
	if err := fx2.pm.Disable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
	rec = fx2.do(http.MethodGet, "/api/v1/me/external-identities", "", soloSess)
	_ = json.Unmarshal(rec.Body.Bytes(), &soloList)
	if len(soloList) != 1 || soloList[0]["label"] != "sso/acme" {
		t.Fatalf("disabled provider binding = %+v", soloList)
	}
}

func TestExternalSignupVerifyGateAndUninstallPurge(t *testing.T) {
	fx := newExtFixture(t)
	ctx := context.Background()
	fx.gate = true

	state, cookie, _ := fx.start(t, "login", "/")
	rec := fx.callbackAcme(extIdentityCode(t, "gate-sub", "gate@example.com", false, "GateUser"), state, cookie)
	expectRedirect(t, rec, "/")
	sess := respCookie(rec, sessionCookie)
	if sess == nil {
		t.Fatal("no session after external signup under verify gate")
	}
	var verified int
	if err := fx.m.DB().QueryRow(`SELECT email_verified FROM users WHERE email = ?`, "gate@example.com").Scan(&verified); err != nil || verified != 0 {
		t.Fatalf("email_verified = %d err=%v", verified, err)
	}
	// Pending account stays gated on account surfaces…
	rec = fx.do(http.MethodGet, "/api/v1/me/external-identities", "", sess)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgEmailVerifyRequired {
		t.Fatalf("pending identities list = %d %s", rec.Code, rec.Body.String())
	}
	// …while the external auth prefix stays reachable for the round-trip.
	rec = fx.do(http.MethodPost, "/api/v1/auth/external/sso/acme/start", `{"intent":"login"}`, sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("pending start = %d %s", rec.Code, rec.Body.String())
	}

	// With the gate off the same session can read its bindings.
	fx.gate = false
	rec = fx.do(http.MethodGet, "/api/v1/me/external-identities", "", sess)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"provider":"acme"`) {
		t.Fatalf("identities list = %d %s", rec.Code, rec.Body.String())
	}

	// Uninstalling the plugin removes its bindings and pending states.
	if err := fx.pm.Uninstall(ctx, "sso", true); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	rec = fx.do(http.MethodGet, "/api/v1/me/external-identities", "", sess)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("bindings survived uninstall: %d %s", rec.Code, rec.Body.String())
	}
	var states int
	if err := fx.m.DB().QueryRow(`SELECT COUNT(*) FROM external_login_states WHERE plugin = ?`, "sso").Scan(&states); err != nil || states != 0 {
		t.Fatalf("external states survived uninstall: %d err=%v", states, err)
	}
	rec = fx.do(http.MethodGet, "/api/v1/site-config", "")
	if strings.Contains(rec.Body.String(), `"provider":"acme"`) {
		t.Fatalf("uninstalled provider still advertised: %s", rec.Body.String())
	}
}

func TestExternalLoginLogsOmitQueryData(t *testing.T) {
	fx := newExtFixture(t)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	const marker = "secret-code-marker-9182"
	state, cookie, _ := fx.start(t, "login", "/")
	rec := fx.callbackAcme(extIdentityCode(t, "log-sub", "log@example.com", true, "LogUser"), state, cookie)
	expectRedirect(t, rec, "/")
	// A failing callback too.
	state2, cookie2, _ := fx.start(t, "login", "/")
	rawCode := `{"subject":"log-sub-2","email":"` + marker + `@example.com","emailVerified":true}`
	rec = fx.callbackAcme(rawCode, state2, cookie2)
	expectRedirect(t, rec, "/")
	// And an explicit state-mismatch callback carrying a secret-looking state.
	rec = fx.callbackAcme(marker, "SECRETSTATE"+marker, nil)
	expectExtError(t, rec, i18n.MsgExternalStateInvalid)

	logs := buf.String()
	for _, forbidden := range []string{state, state2, marker, "log@example.com", cookie.Value} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("external login log leaked %q:\n%s", forbidden, logs)
		}
	}
	if !strings.Contains(logs, "msg=\"external login\"") || !strings.Contains(logs, "phase=callback") || !strings.Contains(logs, "plugin=sso") || !strings.Contains(logs, "provider=acme") {
		t.Fatalf("expected structured external login log lines, got:\n%s", logs)
	}
}
