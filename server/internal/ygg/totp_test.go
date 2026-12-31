package ygg_test

// totp_test.go covers the additive launcher two-factor behavior (M3.3): for
// accounts that confirmed TOTP on the web, the password field is
// "password + 6-digit code"; everything about accounts without TOTP stays on
// the legacy path (covered by the untouched contract suite).
//
// External test package on purpose: internal/store implements the ygg ports,
// so an in-package test cannot import it without a cycle.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
	"skin-nexus/server/internal/ygg"
)

const yggTestPassword = "pw-ok"

func yggTOTPStore(t *testing.T) (*store.Mysql, int64, string) {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "yggtotp.db"), nil)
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
	hash, err := auth.HashArgon2id(yggTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	uid, err := m.CreateUser(ctx, "steve@example.test", "steve", hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatal(err)
	}
	code, err := totp.CodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ok, err := m.VerifyPendingTOTP(ctx, uid, code, time.Now())
	if err != nil || !ok {
		t.Fatalf("pending verify = %v (%v)", ok, err)
	}
	if err := m.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	return m, uid, secret
}

func yggTOTPAPI(t *testing.T, st *store.Mysql, lim *ratelimit.Limiter) http.Handler {
	t.Helper()
	signer, err := ygg.NewLocalSigner(filepath.Join(t.TempDir(), "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	svc := ygg.NewService(st, signer)
	// The per-username auth gap (default 1s) would blur the per-attempt
	// assertions; this suite is about the 2fa lockout key.
	svc.SetAuthGapResolver(func(context.Context) time.Duration { return 0 })
	svc.TOTP = st
	svc.TotpHint = func(lang string) string {
		if lang == "en" {
			return "append the code (en)"
		}
		return "append the code (zh)"
	}
	svc.Limiter = lim
	api := ygg.NewAPI(svc, ygg.MetadataConfig{ServerName: "test", Version: "test"})
	return api.Handler()
}

func yggDo(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func yggAuthBody(ident, password string) string {
	return fmt.Sprintf(`{"username":%q,"password":%q,"clientToken":"ct1"}`, ident, password)
}

func yggCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := totp.CodeAt(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func decodeYggToken(t *testing.T, body []byte) string {
	t.Helper()
	var resp struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.AccessToken == "" {
		t.Fatalf("no accessToken in %s", string(body))
	}
	return resp.AccessToken
}

func assertYggError(t *testing.T, status int, body []byte, wantStatus int, wantMsg string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d; body %s", status, wantStatus, string(body))
	}
	var e struct {
		Error        string `json:"error"`
		ErrorMessage string `json:"errorMessage"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error body is not JSON: %s", string(body))
	}
	if e.Error != "ForbiddenOperationException" {
		t.Fatalf("error code = %q (%s)", e.Error, string(body))
	}
	if wantMsg != "" && e.ErrorMessage != wantMsg {
		t.Fatalf("errorMessage = %q, want %q", e.ErrorMessage, wantMsg)
	}
}

func TestYggdrasilTOTPConcatenationAndFallbacks(t *testing.T) {
	st, uid, secret := yggTOTPStore(t)
	h := yggTOTPAPI(t, st, nil)
	now := time.Now()

	// Password alone: 403 with the localized hint, no token.
	rec := yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword), map[string]string{"Accept-Language": "en-US"})
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (en)")

	// Wrong code (right password) and a space before the code both fail the same way.
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+"000000"), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+" "+yggCode(t, secret, now)), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")
	// Expired step (well outside the ±1 skew window).
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+yggCode(t, secret, now.Add(-3*time.Minute))), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")
	// A backup code is not accepted in the launcher field.
	bcode, err := totp.GenerateBackupCode()
	if err != nil {
		t.Fatal(err)
	}
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+bcode), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")

	// Correct password + current code succeeds (nickname identifier works too).
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve", yggTestPassword+yggCode(t, secret, now)), nil)
	if rec.Code != 200 {
		t.Fatalf("password+code = %d; body %s", rec.Code, rec.Body.String())
	}
	tok1 := decodeYggToken(t, rec.Body.Bytes())

	// The same step cannot be spent twice (replay guard).
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve", yggTestPassword+yggCode(t, secret, now)), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")

	// Refresh is unaffected by TOTP: no password, old access token in, new out.
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/refresh", fmt.Sprintf(`{"accessToken":%q,"clientToken":"ct1"}`, tok1), nil)
	if rec.Code != 200 {
		t.Fatalf("refresh under TOTP = %d; body %s", rec.Code, rec.Body.String())
	}
	tok2 := decodeYggToken(t, rec.Body.Bytes())
	if tok2 == tok1 {
		t.Fatalf("refresh returned the same access token")
	}

	// Signout follows the same rule: password alone does nothing, password+code invalidates.
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/signout", yggAuthBody("steve@example.test", yggTestPassword), nil)
	if rec.Code != 204 {
		t.Fatalf("signout without code = %d", rec.Code)
	}
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/refresh", fmt.Sprintf(`{"accessToken":%q,"clientToken":"ct1"}`, tok2), nil)
	if rec.Code != 200 {
		t.Fatalf("token died on a signout that lacked the code: %d %s", rec.Code, rec.Body.String())
	}
	tok3 := decodeYggToken(t, rec.Body.Bytes())
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/signout", yggAuthBody("steve@example.test", yggTestPassword+yggCode(t, secret, now.Add(totp.Period*time.Second))), nil)
	if rec.Code != 204 {
		t.Fatalf("signout with code = %d", rec.Code)
	}
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/refresh", fmt.Sprintf(`{"accessToken":%q,"clientToken":"ct1"}`, tok3), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "Invalid token.")

	// Once TOTP is disabled the plain password works again.
	if _, err := st.DisableTOTP(context.Background(), uid); err != nil {
		t.Fatal(err)
	}
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword), nil)
	if rec.Code != 200 {
		t.Fatalf("plain password after disable = %d; body %s", rec.Code, rec.Body.String())
	}
}

func TestYggdrasilTOTPSharedLockoutKey(t *testing.T) {
	st, uid, secret := yggTOTPStore(t)
	lim := ratelimit.New(100, time.Minute, 3, 5*time.Minute)
	t.Cleanup(lim.Stop)
	h := yggTOTPAPI(t, st, lim)
	now := time.Now()
	limKey := "2fa:" + strconv.FormatInt(uid, 10)

	// One miss then a success clears the shared counter.
	rec := yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+"000000"), nil)
	assertYggError(t, rec.Code, rec.Body.Bytes(), 403, "append the code (zh)")
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+yggCode(t, secret, now)), nil)
	if rec.Code != 200 {
		t.Fatalf("success after one miss = %d; body %s", rec.Code, rec.Body.String())
	}
	if lim.Locked(limKey) {
		t.Fatalf("2fa key still locked after a successful login")
	}

	// Three misses under one identifier lock 2fa:<uid>.
	for i := 0; i < 3; i++ {
		rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+"000000"), nil)
		if rec.Code != 403 {
			t.Fatalf("miss #%d = %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if !lim.Locked(limKey) {
		t.Fatalf("2fa:%d not locked after three TOTP misses", uid)
	}
	if lim.Locked("id:steve") {
		t.Fatalf("id:steve unexpectedly locked; the shared-key check would prove nothing")
	}
	// A different identifier spelling has its own id key, so it reaches the
	// 2fa lock: 429 with Retry-After even though the code is correct.
	rec = yggDo(t, h, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve", yggTestPassword+yggCode(t, secret, now.Add(totp.Period*time.Second))), nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("locked 2fa login = %d (Retry-After %q) %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}

	// A web-side lock on the same key blocks the launcher too.
	lim2 := ratelimit.New(100, time.Minute, 3, 5*time.Minute)
	t.Cleanup(lim2.Stop)
	h2 := yggTOTPAPI(t, st, lim2)
	for i := 0; i < 3; i++ {
		lim2.Fail(limKey)
	}
	rec = yggDo(t, h2, "POST", "/api/yggdrasil/authserver/authenticate", yggAuthBody("steve@example.test", yggTestPassword+yggCode(t, secret, now.Add(2*totp.Period*time.Second))), nil)
	if rec.Code != 429 {
		t.Fatalf("web lock did not block launcher: %d %s", rec.Code, rec.Body.String())
	}
}
