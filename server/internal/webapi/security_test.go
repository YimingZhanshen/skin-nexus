package webapi

// security_test.go drives the M3 web security flows through the real Handler:
// TOTP enrollment, the split login, backup-code fallback, challenge lifetime,
// the shared 2fa:<uid> lockout key, recent-password re-auth and the login
// device list.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
)

const (
	secEmail    = "alice@example.test"
	secPassword = "hunter2-pass"
)

type secFixture struct {
	b *Backend
	m *store.Mysql
}

func newSecurityFixture(t *testing.T) *secFixture {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "sec.db"), nil)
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
	hash, err := auth.HashArgon2id(secPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateUser(context.Background(), secEmail, "alice", hash, 3, ""); err != nil {
		t.Fatal(err)
	}
	return &secFixture{b: &Backend{Store: m, SiteName: "SkinNexusTest"}, m: m}
}

func (f *secFixture) do(method, path, body, ua string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, "http://skin.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "http://skin.test"+path, nil)
	}
	r.Header.Set("Origin", "https://skin.test")
	if ua != "" {
		r.Header.Set("User-Agent", ua)
	}
	r.RemoteAddr = "198.51.100.7:5555"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.b.Handler().ServeHTTP(rec, r)
	return rec
}

func (f *secFixture) login(identifier, password, ua string) *httptest.ResponseRecorder {
	return f.do(http.MethodPost, "/api/v1/login",
		fmt.Sprintf(`{"identifier":%q,"password":%q}`, identifier, password), ua)
}

func respCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.Value != "" && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

func respErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body is not a JSON error (%d): %q", rec.Code, rec.Body.String())
	}
	return body.Code
}

func secCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := totp.CodeAt(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (f *secFixture) enableTOTP(t *testing.T) string {
	t.Helper()
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := f.m.CreatePendingTOTP(ctx, f.uid(t), secret); err != nil {
		t.Fatal(err)
	}
	if err := f.m.EnableTOTP(ctx, f.uid(t), time.Now()); err != nil {
		t.Fatal(err)
	}
	return secret
}

func (f *secFixture) uid(t *testing.T) int64 {
	t.Helper()
	u, err := f.m.UserByIdentifier(context.Background(), secEmail)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestTwoFactorWebLoginLifecycle(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()

	// Password-only login before 2FA: session issued directly.
	rec := f.login(secEmail, secPassword, "test-agent/1.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d; body %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "two_factor_required") {
		t.Fatalf("plain login must not ask for a second factor: %s", rec.Body.String())
	}
	first := respCookie(rec, sessionCookie)
	if first == nil {
		t.Fatalf("login did not set %s", sessionCookie)
	}

	// Setup refuses a wrong password.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/setup", `{"password":"wrong"}`, "test-agent/1.0", first)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgCurrentPassword {
		t.Fatalf("setup with wrong password = %d %s", rec.Code, rec.Body.String())
	}
	// Setup returns a secret and its otpauth URI.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/setup", fmt.Sprintf(`{"password":%q}`, secPassword), "test-agent/1.0", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup = %d; body %s", rec.Code, rec.Body.String())
	}
	var setup struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	if setup.Secret == "" || !strings.HasPrefix(setup.URI, "otpauth://totp/") || !strings.Contains(setup.URI, "secret="+setup.Secret) {
		t.Fatalf("setup answer = %+v", setup)
	}

	// Enable refuses a wrong code and keeps the pending setup usable.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/enable", `{"code":"000000"}`, "test-agent/1.0", first)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("enable with wrong code = %d %s", rec.Code, rec.Body.String())
	}
	validCode := secCode(t, setup.Secret, time.Now())
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/enable", fmt.Sprintf(`{"code":%q}`, validCode), "test-agent/1.0", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable = %d; body %s", rec.Code, rec.Body.String())
	}
	var enabled struct {
		OK    bool     `json:"ok"`
		Codes []string `json:"backup_codes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled.OK || len(enabled.Codes) != totp.BackupCodeCount {
		t.Fatalf("enable returned ok=%v codes=%d", enabled.OK, len(enabled.Codes))
	}

	// Setup again is refused while enabled.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/setup", fmt.Sprintf(`{"password":%q}`, secPassword), "test-agent/1.0", first)
	if rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgTotpAlreadyEnabled {
		t.Fatalf("second setup = %d %s", rec.Code, rec.Body.String())
	}
	// /me advertises the state.
	rec = f.do(http.MethodGet, "/api/v1/me", "", "test-agent/1.0", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("me = %d", rec.Code)
	}
	var me struct {
		TotpEnabled bool `json:"totp_enabled"`
		BackupLeft  int  `json:"backup_codes_left"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if !me.TotpEnabled || me.BackupLeft != totp.BackupCodeCount {
		t.Fatalf("me totp fields = %+v", me)
	}

	// Password login now stops at the challenge: no session, scoped challenge cookie.
	rec = f.login(secEmail, secPassword, "test-agent/2.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("password step = %d; body %s", rec.Code, rec.Body.String())
	}
	var step struct {
		TwoFactorRequired bool `json:"two_factor_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &step); err != nil || !step.TwoFactorRequired {
		t.Fatalf("password step = %s", rec.Body.String())
	}
	if respCookie(rec, sessionCookie) != nil {
		t.Fatalf("a session was issued before the second factor")
	}
	chal := respCookie(rec, twoFactorCookie)
	if chal == nil {
		t.Fatalf("password step did not set %s", twoFactorCookie)
	}
	if chal.Path != twoFactorCookiePath || !chal.HttpOnly || chal.MaxAge != int(twoFactorChallengeTTL.Seconds()) {
		t.Fatalf("challenge cookie attrs = path=%q httpOnly=%v maxAge=%d", chal.Path, chal.HttpOnly, chal.MaxAge)
	}
	// Missing cookie answers challenge_invalid.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", `{"code":"123456"}`, "test-agent/2.0")
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpChallenge {
		t.Fatalf("2fa without cookie = %d %s", rec.Code, rec.Body.String())
	}
	// Wrong code fails without burning the challenge.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", `{"code":"000000"}`, "test-agent/2.0", chal)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("2fa wrong code = %d %s", rec.Code, rec.Body.String())
	}
	// Correct code completes the login and clears the challenge cookie.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, setup.Secret, time.Now())), "test-agent/2.0", chal)
	if rec.Code != http.StatusOK {
		t.Fatalf("2fa correct code = %d; body %s", rec.Code, rec.Body.String())
	}
	var logged struct {
		ID       int64  `json:"id"`
		Nickname string `json:"nickname"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logged); err != nil {
		t.Fatal(err)
	}
	if logged.ID != f.uid(t) || logged.Nickname != "alice" {
		t.Fatalf("2fa login payload = %+v", logged)
	}
	sess := respCookie(rec, sessionCookie)
	if sess == nil {
		t.Fatalf("2fa login did not set %s", sessionCookie)
	}
	if respCookie(rec, twoFactorCookie) != nil {
		t.Fatalf("challenge cookie was not cleared after success")
	}
	// The challenge is single use.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, setup.Secret, time.Now())), "test-agent/2.0", chal)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpChallenge {
		t.Fatalf("reused challenge = %d %s", rec.Code, rec.Body.String())
	}

	// Replay guard: the same TOTP step cannot complete a second login.
	rec = f.login(secEmail, secPassword, "test-agent/2.0")
	chal2 := respCookie(rec, twoFactorCookie)
	if chal2 == nil {
		t.Fatalf("second challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, validCode), "test-agent/2.0", chal2)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("replayed TOTP step = %d %s", rec.Code, rec.Body.String())
	}
	// The next step's code still works on the same challenge.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, setup.Secret, time.Now().Add(totp.Period*time.Second))), "test-agent/2.0", chal2)
	if rec.Code != http.StatusOK {
		t.Fatalf("next step code = %d; body %s", rec.Code, rec.Body.String())
	}

	// Backup code: works once, then is dead.
	rec = f.login(secEmail, secPassword, "test-agent/3.0")
	chal3 := respCookie(rec, twoFactorCookie)
	if chal3 == nil {
		t.Fatalf("third challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, enabled.Codes[0]), "test-agent/3.0", chal3)
	if rec.Code != http.StatusOK {
		t.Fatalf("backup code login = %d; body %s", rec.Code, rec.Body.String())
	}
	backupSess := respCookie(rec, sessionCookie)
	if backupSess == nil {
		t.Fatalf("backup code login did not set %s", sessionCookie)
	}
	rec = f.login(secEmail, secPassword, "test-agent/3.0")
	chal4 := respCookie(rec, twoFactorCookie)
	if chal4 == nil {
		t.Fatalf("fourth challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, enabled.Codes[0]), "test-agent/3.0", chal4)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("reused backup code = %d %s", rec.Code, rec.Body.String())
	}
	// /me shows nine left.
	rec = f.do(http.MethodGet, "/api/v1/me", "", "test-agent/3.0", backupSess)
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if me.BackupLeft != totp.BackupCodeCount-1 {
		t.Fatalf("backup_codes_left = %d, want %d", me.BackupLeft, totp.BackupCodeCount-1)
	}

	// Regenerate backup codes: the old remaining codes stop working, the count resets.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/backup-codes", `{"password":"wrong"}`, "test-agent/1.0", first)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgCurrentPassword {
		t.Fatalf("backup-codes wrong password = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/backup-codes", fmt.Sprintf(`{"password":%q}`, secPassword), "test-agent/1.0", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("backup-codes = %d; body %s", rec.Code, rec.Body.String())
	}
	var regen struct {
		Codes []string `json:"backup_codes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &regen); err != nil {
		t.Fatal(err)
	}
	if len(regen.Codes) != totp.BackupCodeCount {
		t.Fatalf("regenerated %d codes", len(regen.Codes))
	}
	rec = f.login(secEmail, secPassword, "test-agent/3.0")
	chal5 := respCookie(rec, twoFactorCookie)
	if chal5 == nil {
		t.Fatalf("fifth challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, enabled.Codes[1]), "test-agent/3.0", chal5)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("old backup code survived regeneration: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, regen.Codes[0]), "test-agent/3.0", chal5)
	if rec.Code != http.StatusOK {
		t.Fatalf("new backup code = %d; body %s", rec.Code, rec.Body.String())
	}

	// Disable: wrong password refused, right password removes TOTP + backup codes.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/disable", `{"password":"wrong"}`, "test-agent/1.0", first)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgCurrentPassword {
		t.Fatalf("disable wrong password = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/disable", fmt.Sprintf(`{"password":%q}`, secPassword), "test-agent/1.0", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable = %d; body %s", rec.Code, rec.Body.String())
	}
	if left, err := f.m.CountBackupCodesLeft(ctx, f.uid(t)); err != nil || left != 0 {
		t.Fatalf("backup codes after disable = %d (err %v)", left, err)
	}
	// Password-only login is direct again.
	rec = f.login(secEmail, secPassword, "test-agent/4.0")
	if rec.Code != http.StatusOK || respCookie(rec, sessionCookie) == nil || strings.Contains(rec.Body.String(), "two_factor_required") {
		t.Fatalf("login after disable = %d; body %s", rec.Code, rec.Body.String())
	}
	// Backup-code endpoint on a non-2FA account answers totp.not_enabled.
	rec = f.do(http.MethodPost, "/api/v1/me/2fa/backup-codes", fmt.Sprintf(`{"password":%q}`, secPassword), "test-agent/1.0", first)
	if rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgTotpNotEnabled {
		t.Fatalf("backup-codes while disabled = %d %s", rec.Code, rec.Body.String())
	}
}

func TestTwoFactorChallengeBurnsAfterMaxAttemptsAndExpires(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	secret := f.enableTOTP(t)

	rec := f.login(secEmail, secPassword, "test-agent/1.0")
	chal := respCookie(rec, twoFactorCookie)
	if chal == nil {
		t.Fatalf("challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < store.MaxChallengeAttempts; i++ {
		rec = f.do(http.MethodPost, "/api/v1/login/2fa", `{"code":"000000"}`, "test-agent/1.0", chal)
		if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
			t.Fatalf("wrong code #%d = %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	// The challenge is burnt: even the right code now meets challenge_invalid.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, secret, time.Now())), "test-agent/1.0", chal)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpChallenge {
		t.Fatalf("code after %d failures = %d %s", store.MaxChallengeAttempts, rec.Code, rec.Body.String())
	}
	if respCookie(rec, twoFactorCookie) != nil {
		t.Fatalf("burnt challenge cookie was not cleared")
	}

	// An expired challenge row is refused the same way.
	tok := "expired-challenge-token"
	if err := f.m.CreateLoginChallenge(ctx, sha256Hex(tok), f.uid(t), twoFactorChallengePurp, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, secret, time.Now())), "test-agent/1.0",
		&http.Cookie{Name: twoFactorCookie, Value: tok})
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgTotpChallenge {
		t.Fatalf("expired challenge = %d %s", rec.Code, rec.Body.String())
	}
}

func TestTwoFactorLoginSharesFailureLockout(t *testing.T) {
	f := newSecurityFixture(t)
	lim := ratelimit.New(100, time.Minute, 3, 5*time.Minute)
	t.Cleanup(lim.Stop)
	f.b.Limiter = lim
	secret := f.enableTOTP(t)

	rec := f.login(secEmail, secPassword, "test-agent/1.0")
	chal := respCookie(rec, twoFactorCookie)
	if chal == nil {
		t.Fatalf("challenge missing: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 3; i++ {
		rec = f.do(http.MethodPost, "/api/v1/login/2fa", `{"code":"000000"}`, "test-agent/1.0", chal)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code #%d = %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	// Three failures lock 2fa:<uid>; even the correct code is refused with retry info.
	rec = f.do(http.MethodPost, "/api/v1/login/2fa", fmt.Sprintf(`{"code":%q}`, secCode(t, secret, time.Now())), "test-agent/1.0", chal)
	if rec.Code != http.StatusTooManyRequests || respErrorCode(t, rec) != i18n.MsgRateLimited {
		t.Fatalf("locked 2fa = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("locked 2fa response lacks Retry-After")
	}
	var body struct {
		RetryAfter int `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.RetryAfter <= 0 {
		t.Fatalf("locked 2fa body = %s", rec.Body.String())
	}
	// The password step is a different key and still reaches the challenge.
	rec = f.login(secEmail, secPassword, "test-agent/1.0")
	if rec.Code != http.StatusOK || respCookie(rec, twoFactorCookie) == nil {
		t.Fatalf("password step while 2fa locked = %d %s", rec.Code, rec.Body.String())
	}
}

type sessionItem struct {
	ID         string     `json:"id"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastAuthAt *time.Time `json:"last_auth_at"`
	IP         string     `json:"ip"`
	UserAgent  string     `json:"user_agent"`
	Current    bool       `json:"current"`
}

func TestSessionListRevokeAndReauth(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	uid := f.uid(t)

	// Password-only login: the session carries UA/IP and is fresh on arrival.
	rec := f.login(secEmail, secPassword, "TestBrowser/1.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d; body %s", rec.Code, rec.Body.String())
	}
	sessA := respCookie(rec, sessionCookie)
	if sessA == nil {
		t.Fatalf("login did not set %s", sessionCookie)
	}
	cookieReq := func(tok string) *http.Request {
		r := &http.Request{Header: http.Header{}}
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		return r
	}
	if !f.b.reauthFresh(ctx, uid, cookieReq(sessA.Value)) {
		t.Fatalf("fresh login session must pass reauthFresh")
	}
	// A legacy session (no metadata, no last_auth_at) is listed with empty fields and is not fresh.
	if err := f.m.CreateSession(ctx, "legacy-session-token", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	legacy := &http.Cookie{Name: sessionCookie, Value: "legacy-session-token"}
	if f.b.reauthFresh(ctx, uid, cookieReq(legacy.Value)) {
		t.Fatalf("legacy session without last_auth_at must not be fresh")
	}

	// List: two rows, exactly the caller's is current, legacy row has empty metadata.
	rec = f.do(http.MethodGet, "/api/v1/me/sessions", "", "TestBrowser/1.0", sessA)
	if rec.Code != http.StatusOK {
		t.Fatalf("sessions = %d; body %s", rec.Code, rec.Body.String())
	}
	var list []sessionItem
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("sessions = %d rows, want 2: %s", len(list), rec.Body.String())
	}
	var cur, other *sessionItem
	for i := range list {
		if list[i].Current {
			cur = &list[i]
		} else {
			other = &list[i]
		}
	}
	if cur == nil || other == nil {
		t.Fatalf("current marker wrong: %s", rec.Body.String())
	}
	wantCurID := sha256Hex(sessA.Value)[:16]
	if cur.ID != wantCurID || cur.IP != "198.51.100.7" || cur.UserAgent != "TestBrowser/1.0" || cur.LastAuthAt == nil {
		t.Fatalf("current row = %+v", *cur)
	}
	if other.ID != sha256Hex("legacy-session-token")[:16] || other.IP != "" || other.UserAgent != "" || other.LastAuthAt != nil {
		t.Fatalf("legacy row = %+v", *other)
	}

	// Malformed and unknown ids.
	rec = f.do(http.MethodDelete, "/api/v1/me/sessions/not-hex", "", "TestBrowser/1.0", sessA)
	if rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgBadID {
		t.Fatalf("bad session id = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodDelete, "/api/v1/me/sessions/0000000000000000", "", "TestBrowser/1.0", sessA)
	if rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgSessionNotFound {
		t.Fatalf("unknown session id = %d %s", rec.Code, rec.Body.String())
	}
	// Revoke the other session by prefix; its cookie stops working.
	rec = f.do(http.MethodDelete, "/api/v1/me/sessions/"+other.ID, "", "TestBrowser/1.0", sessA)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d; body %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodGet, "/api/v1/me", "", "TestBrowser/1.0", legacy)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session still works: %d", rec.Code)
	}
	rec = f.do(http.MethodGet, "/api/v1/me/sessions", "", "TestBrowser/1.0", sessA)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Current {
		t.Fatalf("list after revoke = %s", rec.Body.String())
	}

	// revoke-others signs every other device out and leaves the caller in.
	rec = f.login(secEmail, secPassword, "TestBrowser/2.0")
	sessB := respCookie(rec, sessionCookie)
	if sessB == nil {
		t.Fatalf("second login failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/me/sessions/revoke-others", "", "TestBrowser/1.0", sessA)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke-others = %d; body %s", rec.Code, rec.Body.String())
	}
	var rev struct {
		OK      bool  `json:"ok"`
		Revoked int64 `json:"revoked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rev); err != nil || !rev.OK || rev.Revoked != 1 {
		t.Fatalf("revoke-others body = %s", rec.Body.String())
	}
	if rec = f.do(http.MethodGet, "/api/v1/me", "", "TestBrowser/2.0", sessB); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other session survived revoke-others: %d", rec.Code)
	}
	if rec = f.do(http.MethodGet, "/api/v1/me", "", "TestBrowser/1.0", sessA); rec.Code != http.StatusOK {
		t.Fatalf("current session lost after revoke-others: %d", rec.Code)
	}

	// Reauth on a stale session: wrong password does not refresh; right password does.
	if err := f.m.CreateSession(ctx, "stale-token", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stale := &http.Cookie{Name: sessionCookie, Value: "stale-token"}
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", `{"password":"wrong"}`, "TestBrowser/1.0", stale)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgCurrentPassword {
		t.Fatalf("reauth wrong password = %d %s", rec.Code, rec.Body.String())
	}
	if f.b.reauthFresh(ctx, uid, cookieReq(stale.Value)) {
		t.Fatalf("failed reauth must not refresh last_auth_at")
	}
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", fmt.Sprintf(`{"password":%q}`, secPassword), "TestBrowser/1.0", stale)
	if rec.Code != http.StatusOK {
		t.Fatalf("reauth = %d; body %s", rec.Code, rec.Body.String())
	}
	if !f.b.reauthFresh(ctx, uid, cookieReq(stale.Value)) {
		t.Fatalf("reauth did not refresh last_auth_at")
	}
	rec = f.do(http.MethodGet, "/api/v1/me/sessions", "", "TestBrowser/1.0", stale)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	foundTouched := false
	for _, s := range list {
		if s.ID == sha256Hex("stale-token")[:16] {
			foundTouched = s.LastAuthAt != nil
		}
	}
	if !foundTouched {
		t.Fatalf("reauth timestamp not visible in session list: %s", rec.Body.String())
	}

	// With TOTP on, reauth demands a live code; replaying the step is refused.
	secret := f.enableTOTP(t)
	if err := f.m.CreateSession(ctx, "stale-token-2", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	s2 := &http.Cookie{Name: sessionCookie, Value: "stale-token-2"}
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", fmt.Sprintf(`{"password":%q}`, secPassword), "TestBrowser/1.0", s2)
	if rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgMissingField {
		t.Fatalf("reauth without code = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", fmt.Sprintf(`{"password":%q,"code":"000000"}`, secPassword), "TestBrowser/1.0", s2)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("reauth wrong code = %d %s", rec.Code, rec.Body.String())
	}
	code := secCode(t, secret, time.Now())
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", fmt.Sprintf(`{"password":%q,"code":%q}`, secPassword, code), "TestBrowser/1.0", s2)
	if rec.Code != http.StatusOK {
		t.Fatalf("reauth with code = %d; body %s", rec.Code, rec.Body.String())
	}
	if !f.b.reauthFresh(ctx, uid, cookieReq(s2.Value)) {
		t.Fatalf("reauth with TOTP did not refresh last_auth_at")
	}
	if err := f.m.CreateSession(ctx, "stale-token-3", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	s3 := &http.Cookie{Name: sessionCookie, Value: "stale-token-3"}
	rec = f.do(http.MethodPost, "/api/v1/me/reauth", fmt.Sprintf(`{"password":%q,"code":%q}`, secPassword, code), "TestBrowser/1.0", s3)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgTotpInvalid {
		t.Fatalf("replayed reauth code = %d %s", rec.Code, rec.Body.String())
	}
}
