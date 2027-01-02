package webapi

// Regression tests for the 2027-01 audit batch B (#8, #9): rate limiting on
// session-scoped credential checks, TOTP-disable session hygiene, and
// password change/reset revocation and atomicity guarantees.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/totp"
)

func enableTOTPForTest(t *testing.T, f *pkFixture, uid int64) {
	t.Helper()
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.CreatePendingTOTP(context.Background(), uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := f.m.EnableTOTP(context.Background(), uid, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestSensitiveEndpointsShareLoginLimiter(t *testing.T) {
	f := newPasskeyFixture(t)
	f.b.Limiter = ratelimit.New(1000, time.Minute, 3, 5*time.Minute)
	email := "rl-hardening@example.test"
	uid := f.createUser(t, email, "rlhard", pkPassword)
	sess := f.login(t, email, pkPassword)
	enableTOTPForTest(t, f, uid)

	cases := []struct {
		name       string
		path       string
		body       string
		badStatus  int
		goodBody   string
	}{
		{"totp setup", "/api/v1/me/2fa/setup", `{"password":"wrong-password"}`, http.StatusForbidden, fmt.Sprintf(`{"password":%q}`, pkPassword)},
		{"totp disable", "/api/v1/me/2fa/disable", `{"password":"wrong-password"}`, http.StatusForbidden, fmt.Sprintf(`{"password":%q}`, pkPassword)},
		{"totp backup codes", "/api/v1/me/2fa/backup-codes", `{"password":"wrong-password"}`, http.StatusForbidden, fmt.Sprintf(`{"password":%q}`, pkPassword)},
		{"reauth", "/api/v1/me/reauth", `{"password":"wrong-password"}`, http.StatusForbidden, fmt.Sprintf(`{"password":%q}`, pkPassword)},
		{"password change", "/api/v1/me/password", `{"currentPassword":"wrong-password","newPassword":"new-password-123"}`, http.StatusUnauthorized, fmt.Sprintf(`{"currentPassword":%q,"newPassword":"new-password-123"}`, pkPassword)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 1; i <= 3; i++ {
				rec := f.do(http.MethodPost, tc.path, tc.body, sess)
				if rec.Code != tc.badStatus {
					t.Fatalf("wrong attempt %d: status=%d body=%s, want %d", i, rec.Code, rec.Body.String(), tc.badStatus)
				}
			}
			rec := f.do(http.MethodPost, tc.path, tc.body, sess)
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("4th wrong attempt: status=%d body=%s, want 429", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), `"retry_after_seconds"`) {
				t.Fatalf("429 lacks retry hints: header=%q body=%s", rec.Header().Get("Retry-After"), rec.Body.String())
			}
			// While locked even the correct password must not be checked.
			rec = f.do(http.MethodPost, tc.path, tc.goodBody, sess)
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("correct password while locked: status=%d body=%s, want 429", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestTOTPEnableFailedCodesAreRateLimited(t *testing.T) {
	f := newPasskeyFixture(t)
	f.b.Limiter = ratelimit.New(1000, time.Minute, 3, 5*time.Minute)
	email := "rl-enable@example.test"
	uid := f.createUser(t, email, "rlenable", pkPassword)
	sess := f.login(t, email, pkPassword)
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.CreatePendingTOTP(context.Background(), uid, secret); err != nil {
		t.Fatal(err)
	}
	body := `{"code":"definitely-not-a-code"}`
	for i := 1; i <= 3; i++ {
		rec := f.do(http.MethodPost, "/api/v1/me/2fa/enable", body, sess)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("wrong code %d: status=%d body=%s, want 403", i, rec.Code, rec.Body.String())
		}
	}
	rec := f.do(http.MethodPost, "/api/v1/me/2fa/enable", body, sess)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("4th wrong code: status=%d body=%s, want 429", rec.Code, rec.Body.String())
	}
}

func TestTOTPDisableRevokesOtherSessions(t *testing.T) {
	f := newPasskeyFixture(t)
	email := "totp-hardening@example.test"
	uid := f.createUser(t, email, "totphard", pkPassword)
	sessA := f.login(t, email, pkPassword)
	sessB := f.login(t, email, pkPassword)
	enableTOTPForTest(t, f, uid)

	for name, c := range map[string]*http.Cookie{"A": sessA, "B": sessB} {
		if rec := f.do(http.MethodGet, "/api/v1/me", "", c); rec.Code != http.StatusOK {
			t.Fatalf("session %s not valid before disable: %d", name, rec.Code)
		}
	}
	rec := f.do(http.MethodPost, "/api/v1/me/2fa/disable", fmt.Sprintf(`{"password":%q}`, pkPassword), sessA)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable failed: %d %s", rec.Code, rec.Body.String())
	}
	if recB := f.do(http.MethodGet, "/api/v1/me", "", sessB); recB.Code != http.StatusUnauthorized {
		t.Fatalf("other session after disable: status=%d body=%.120s, want 401", recB.Code, recB.Body.String())
	}
	if recA := f.do(http.MethodGet, "/api/v1/me", "", sessA); recA.Code != http.StatusOK {
		t.Fatalf("caller session after disable: status=%d, want 200", recA.Code)
	}
	if rows := f.countRows(t, "SELECT COUNT(*) FROM web_sessions WHERE user_id = ?", uid); rows != 1 {
		t.Fatalf("web_sessions rows left=%d, want 1 (caller only)", rows)
	}
}

// #9a: the password hash is stored, but revoking the old yggdrasil tokens
// fails. The endpoint must not claim success.
func TestPasswordChangeSurfacesRevocationFailure(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	email := "pwrevoke@example.test"
	uid := f.createUser(t, email, "pwrevoke", pkPassword)
	sess := f.login(t, email, pkPassword)

	if _, err := f.m.DB().ExecContext(ctx, `ALTER TABLE ygg_tokens RENAME TO ygg_tokens_hardening_bak`); err != nil {
		t.Fatalf("rename ygg_tokens: %v", err)
	}
	rec := f.do(http.MethodPost, "/api/v1/me/password",
		fmt.Sprintf(`{"currentPassword":%q,"newPassword":"new-password-123"}`, pkPassword), sess)
	restoreErr := func() error {
		_, err := f.m.DB().ExecContext(ctx, `ALTER TABLE ygg_tokens_hardening_bak RENAME TO ygg_tokens`)
		return err
	}()
	if restoreErr != nil {
		t.Fatalf("restore ygg_tokens: %v", restoreErr)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s, want 500 (revocation failed)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"password_changed":true`) {
		t.Fatalf("body must tell the client the password did change: %s", rec.Body.String())
	}
	if oldOK, _ := f.m.VerifyPassword(ctx, uid, pkPassword); oldOK {
		t.Fatal("old password still valid")
	}
	if newOK, _ := f.m.VerifyPassword(ctx, uid, "new-password-123"); !newOK {
		t.Fatal("new password not stored")
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM audit_log WHERE actor_uid=? AND action='password_change_token_revoke_failed'`, uid); n != 1 {
		t.Fatalf("revocation-failure audit rows=%d, want 1", n)
	}
}

// #9b: an OIDC revocation hook failure is surfaced, and the remaining
// revocation steps (other web sessions) still run.
func TestPasswordChangeHookFailureStillPurgesSessions(t *testing.T) {
	f := newPasskeyFixture(t)
	email := "pwhook@example.test"
	uid := f.createUser(t, email, "pwhook", pkPassword)
	sessA := f.login(t, email, pkPassword)
	sessB := f.login(t, email, pkPassword)
	f.b.OnPasswordChange = func(int64) error { return errors.New("oidc backend unavailable") }

	rec := f.do(http.MethodPost, "/api/v1/me/password",
		fmt.Sprintf(`{"currentPassword":%q,"newPassword":"new-password-123"}`, pkPassword), sessA)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s, want 500", rec.Code, rec.Body.String())
	}
	if recB := f.do(http.MethodGet, "/api/v1/me", "", sessB); recB.Code != http.StatusUnauthorized {
		t.Fatalf("other session after hook failure: status=%d, want 401", recB.Code)
	}
	if recA := f.do(http.MethodGet, "/api/v1/me", "", sessA); recA.Code != http.StatusOK {
		t.Fatalf("caller session after hook failure: status=%d, want 200", recA.Code)
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM audit_log WHERE actor_uid=? AND action='password_change_oidc_revoke_failed'`, uid); n != 1 {
		t.Fatalf("oidc-failure audit rows=%d, want 1", n)
	}
}

// #9c: a failed password write during reset must roll the token claim back,
// leaving the link usable; a successful reset still makes it single-use.
func TestPasswordResetIsAtomicWithTokenClaim(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	uid := f.createUser(t, "reset-atomic@example.test", "resetatomic", pkPassword)
	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		t.Fatal(err)
	}
	raw := hex.EncodeToString(rawBytes)
	digest := sha256.Sum256([]byte(raw))
	tokenHash := hex.EncodeToString(digest[:])
	if err := f.m.CreatePasswordResetToken(ctx, uid, tokenHash, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.DB().ExecContext(ctx,
		`CREATE TRIGGER hardening_fail_pw BEFORE UPDATE OF password ON users BEGIN SELECT RAISE(ABORT, 'injected SetPasswordHash failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	body := fmt.Sprintf(`{"token":%q,"password":"new-password-123"}`, raw)
	rec := f.do(http.MethodPost, "/api/v1/password/reset", body)
	if _, err := f.m.DB().ExecContext(ctx, `DROP TRIGGER hardening_fail_pw`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("reset with failing password write: status=%d body=%s, want 500", rec.Code, rec.Body.String())
	}
	if oldOK, _ := f.m.VerifyPassword(ctx, uid, pkPassword); !oldOK {
		t.Fatal("old password changed despite failed write")
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM password_reset_tokens WHERE token_hash=? AND used_at IS NULL`, tokenHash); n != 1 {
		t.Fatalf("unused reset token rows=%d, want 1 after rolled-back write", n)
	}

	rec2 := f.do(http.MethodPost, "/api/v1/password/reset", body)
	if rec2.Code != http.StatusOK {
		t.Fatalf("retry with the same link: status=%d body=%s, want 200", rec2.Code, rec2.Body.String())
	}
	if newOK, _ := f.m.VerifyPassword(ctx, uid, "new-password-123"); !newOK {
		t.Fatal("new password not stored on retry")
	}
	rec3 := f.do(http.MethodPost, "/api/v1/password/reset", body)
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("replay after success: status=%d body=%s, want 400", rec3.Code, rec3.Body.String())
	}
}
