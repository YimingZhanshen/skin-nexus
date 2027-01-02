package webapi

// Account security endpoints (M3): TOTP enrollment, backup codes, the second
// login step, recent-password re-authentication and the login-device list.
//
// On these session-scoped routes a wrong re-entered password or TOTP code is
// refused with 403, never 401: the web client treats every 401 as session loss
// and signs the player out, which would turn a typo on the enable/disable form
// into a logout (and a re-login that itself demands a code). 401 stays reserved
// for "not logged in".

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
	"skin-nexus/server/internal/ygg"
)

const (
	twoFactorCookie        = "skin_2fa"
	twoFactorCookiePath    = "/api/v1/login/2fa"
	twoFactorChallengeTTL  = 5 * time.Minute
	twoFactorChallengePurp = "login"
	reauthMaxAge           = 10 * time.Minute
	sessionIDPrefixLen     = 16
)

var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func clearTwoFactorCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: twoFactorCookie, Value: "", Path: twoFactorCookiePath, MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
	})
}

// siteIssuer is the label the authenticator app groups entries under.
func (b *Backend) siteIssuer(ctx context.Context) string {
	if v, ok, err := b.Store.GetOption(ctx, "site_name"); err == nil && ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if s := strings.TrimSpace(b.SiteName); s != "" {
		return s
	}
	return "SkinNexus"
}

// reauthFresh reports whether the caller's session proved a password recently
// (default 10 minutes). Sensitive actions (linking an external identity,
// adding a passkey) consult this before trusting the cookie alone.
func (b *Backend) reauthFresh(ctx context.Context, uid int64, r *http.Request) bool {
	tok := sessionCookieValue(r)
	if tok == "" {
		return false
	}
	ts, ok, err := b.Store.SessionLastAuth(ctx, uid, tok)
	if err != nil || !ok {
		return false
	}
	return time.Since(ts) <= reauthMaxAge
}

// requireRecentAuth answers the reauth_required error (403) when the session
// is not fresh; returns true when the caller may proceed.
func (b *Backend) requireRecentAuth(w http.ResponseWriter, r *http.Request, uid int64) bool {
	if b.reauthFresh(r.Context(), uid, r) {
		return true
	}
	writeErrCode(w, http.StatusForbidden, "re-enter your password to continue", i18n.MsgReauthRequired)
	return false
}

// Session-scoped endpoints that re-verify a password or a TOTP code are
// password-guessing surfaces just like /login (audit #8): without the shared
// limiter a hijacked session could brute-force the account password here
// while /login was locked. Buckets are per account *and* per action so one
// locked form does not deny the others to the legitimate owner.
func sensitiveLimitKey(action string, uid int64) string {
	return "sec:" + action + ":" + strconv.FormatInt(uid, 10)
}

// sensitiveLocked answers 429 (with Retry-After) while the (account, action)
// failure bucket is locked; returns true when the handler must stop.
func (b *Backend) sensitiveLocked(w http.ResponseWriter, action string, uid int64) bool {
	if b.Limiter == nil {
		return false
	}
	key := sensitiveLimitKey(action, uid)
	if !b.Limiter.Locked(key) {
		return false
	}
	ra := int(b.Limiter.RetryAfter(key).Seconds()) + 1
	w.Header().Set("Retry-After", strconv.Itoa(ra))
	writeErrExtras(w, http.StatusTooManyRequests, "too many attempts, try again later",
		i18n.MsgRateLimited, map[string]any{"retry_after_seconds": ra})
	return true
}

func (b *Backend) sensitiveFailed(action string, uid int64) {
	if b.Limiter != nil {
		b.Limiter.Fail(sensitiveLimitKey(action, uid))
	}
}

func (b *Backend) sensitiveSucceeded(action string, uid int64) {
	if b.Limiter != nil {
		b.Limiter.Succeed(sensitiveLimitKey(action, uid))
	}
}

// POST /api/v1/me/2fa/setup {password} — generate a pending secret (not yet
// enabled) and return it with the otpauth URI for the QR code.
func (b *Backend) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if b.sensitiveLocked(w, "totp-setup", uid) {
		return
	}
	ok, err := b.Store.VerifyPassword(r.Context(), uid, req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		b.sensitiveFailed("totp-setup", uid)
		writeErrCode(w, http.StatusForbidden, "current password is incorrect", i18n.MsgCurrentPassword)
		return
	}
	b.sensitiveSucceeded("totp-setup", uid)
	enabled, err := b.Store.TOTPEnabled(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if enabled {
		writeErrCode(w, http.StatusConflict, "two-factor authentication is already enabled", i18n.MsgTotpAlreadyEnabled)
		return
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if err := b.Store.CreatePendingTOTP(r.Context(), uid, secret); err != nil {
		if errors.Is(err, store.ErrTOTPAlreadyEnabled) {
			writeErrCode(w, http.StatusConflict, "two-factor authentication is already enabled", i18n.MsgTotpAlreadyEnabled)
			return
		}
		writeInternal(r, w, err)
		return
	}
	u, err := b.Store.UserByID(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	account := u.Nickname
	if email, _, err := b.Store.SAUserEmail(r.Context(), uid); err == nil && email != "" {
		account = email
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":      secret,
		"otpauth_uri": totp.OTPAuthURI(b.siteIssuer(r.Context()), account, secret),
	})
}

// POST /api/v1/me/2fa/enable {code} — confirm the pending secret; returns the
// ten backup codes exactly once.
func (b *Backend) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if b.sensitiveLocked(w, "totp-enable", uid) {
		return
	}
	enabled, err := b.Store.TOTPEnabled(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if enabled {
		writeErrCode(w, http.StatusConflict, "two-factor authentication is already enabled", i18n.MsgTotpAlreadyEnabled)
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeErrCode(w, http.StatusBadRequest, "verification code is required", i18n.MsgMissingField)
		return
	}
	now := time.Now()
	ok, err := b.Store.VerifyPendingTOTP(r.Context(), uid, code, now)
	if errors.Is(err, store.ErrTOTPNotStarted) {
		writeErrCode(w, http.StatusConflict, "start setup first", i18n.MsgTotpNotStarted)
		return
	}
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		b.sensitiveFailed("totp-enable", uid)
		writeErrCode(w, http.StatusForbidden, "invalid verification code", i18n.MsgTotpInvalid)
		return
	}
	if err := b.Store.EnableTOTP(r.Context(), uid, now); err != nil {
		switch {
		case errors.Is(err, store.ErrTOTPAlreadyEnabled):
			writeErrCode(w, http.StatusConflict, "two-factor authentication is already enabled", i18n.MsgTotpAlreadyEnabled)
		case errors.Is(err, store.ErrTOTPNotStarted):
			writeErrCode(w, http.StatusConflict, "start setup first", i18n.MsgTotpNotStarted)
		default:
			writeInternal(r, w, err)
		}
		return
	}
	b.sensitiveSucceeded("totp-enable", uid)
	codes, err := totp.GenerateBackupCodes(totp.BackupCodeCount)
	if err != nil {
		_, _ = b.Store.DisableTOTP(r.Context(), uid)
		writeInternal(r, w, err)
		return
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = totp.HashBackupCode(totp.NormalizeBackupCode(c))
	}
	if err := b.Store.ReplaceBackupCodes(r.Context(), uid, hashes); err != nil {
		// Do not leave TOTP on without the recovery codes we promised to show.
		_, _ = b.Store.DisableTOTP(r.Context(), uid)
		writeInternal(r, w, err)
		return
	}
	_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityTOTPEnabled, 0, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "backup_codes": codes})
}

// POST /api/v1/me/2fa/disable {password}
func (b *Backend) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if b.sensitiveLocked(w, "totp-disable", uid) {
		return
	}
	ok, err := b.Store.VerifyPassword(r.Context(), uid, req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		b.sensitiveFailed("totp-disable", uid)
		writeErrCode(w, http.StatusForbidden, "current password is incorrect", i18n.MsgCurrentPassword)
		return
	}
	b.sensitiveSucceeded("totp-disable", uid)
	enabled, err := b.Store.TOTPEnabled(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !enabled {
		writeErrCode(w, http.StatusConflict, "two-factor authentication is not enabled", i18n.MsgTotpNotEnabled)
		return
	}
	if _, err := b.Store.DisableTOTP(r.Context(), uid); err != nil {
		writeInternal(r, w, err)
		return
	}
	_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityTOTPDisabled, 0, "")
	// Dropping the second factor is a security downgrade: sessions opened on
	// other devices under the old protection must not keep riding on it.
	// The caller's own session (which just re-proved the password) stays.
	if err := b.Store.DeleteUserSessionsExcept(r.Context(), uid, sessionCookieValue(r)); err != nil {
		b.Store.InsertAudit(r.Context(), uid, "totp_disable_session_purge_failed", map[string]any{"error": err.Error()})
		slog.Warn("webapi: totp disabled but session purge failed", "uid", uid, "error", err)
		writeErrExtras(w, http.StatusInternalServerError,
			"two-factor authentication was disabled, but signing out other sessions failed; sign out and sign in again",
			i18n.MsgInternal, map[string]any{"totp_disabled": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// POST /api/v1/me/2fa/backup-codes {password} — replace the ten codes.
func (b *Backend) handleTOTPBackupCodes(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if b.sensitiveLocked(w, "totp-backup-codes", uid) {
		return
	}
	ok, err := b.Store.VerifyPassword(r.Context(), uid, req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		b.sensitiveFailed("totp-backup-codes", uid)
		writeErrCode(w, http.StatusForbidden, "current password is incorrect", i18n.MsgCurrentPassword)
		return
	}
	b.sensitiveSucceeded("totp-backup-codes", uid)
	enabled, err := b.Store.TOTPEnabled(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !enabled {
		writeErrCode(w, http.StatusConflict, "two-factor authentication is not enabled", i18n.MsgTotpNotEnabled)
		return
	}
	codes, err := totp.GenerateBackupCodes(totp.BackupCodeCount)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = totp.HashBackupCode(totp.NormalizeBackupCode(c))
	}
	if err := b.Store.ReplaceBackupCodes(r.Context(), uid, hashes); err != nil {
		writeInternal(r, w, err)
		return
	}
	_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityBackupCodes, 0, "")
	writeJSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}

// POST /api/v1/me/reauth {password, code?} — re-enter credentials for a
// sensitive action; stamps last_auth_at on the caller's session.
func (b *Backend) handleReauth(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if b.sensitiveLocked(w, "reauth", uid) {
		return
	}
	ok, err := b.Store.VerifyPassword(r.Context(), uid, req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		b.sensitiveFailed("reauth", uid)
		writeErrCode(w, http.StatusForbidden, "current password is incorrect", i18n.MsgCurrentPassword)
		return
	}
	enabled, err := b.Store.TOTPEnabled(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if enabled {
		code := strings.TrimSpace(req.Code)
		if code == "" {
			writeErrCode(w, http.StatusBadRequest, "verification code is required", i18n.MsgMissingField)
			return
		}
		ok, err := b.Store.VerifyTOTP(r.Context(), uid, code, time.Now())
		if err != nil {
			writeInternal(r, w, err)
			return
		}
		if !ok {
			b.sensitiveFailed("reauth", uid)
			writeErrCode(w, http.StatusForbidden, "invalid verification code", i18n.MsgTotpInvalid)
			return
		}
	}
	if err := b.Store.TouchLastAuth(r.Context(), uid, sessionCookieValue(r), time.Now()); err != nil {
		writeInternal(r, w, err)
		return
	}
	b.sensitiveSucceeded("reauth", uid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GET /api/v1/me/sessions — the login-devices list (digest prefixes only).
func (b *Backend) handleSessionsList(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	list, err := b.Store.ListUserSessions(r.Context(), uid, sessionCookieValue(r))
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// DELETE /api/v1/me/sessions/{id} — revoke one of the caller's sessions.
func (b *Backend) handleSessionRevoke(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if len(id) != sessionIDPrefixLen || !sessionIDRe.MatchString(id) {
		writeErrCode(w, http.StatusBadRequest, "bad session id", i18n.MsgBadID)
		return
	}
	ok, err := b.Store.RevokeSessionByPrefix(r.Context(), uid, id)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		writeErrCode(w, http.StatusNotFound, "session not found", i18n.MsgSessionNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// POST /api/v1/me/sessions/revoke-others — sign every other device out.
func (b *Backend) handleSessionsRevokeOthers(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	n, err := b.Store.RevokeOtherSessions(r.Context(), uid, sessionCookieValue(r))
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

// handleLogin2FA: POST /api/v1/login/2fa {code} — the second step after a
// correct password when TOTP is enabled. Accepts an authenticator code or a
// single-use backup code; the challenge cookie is the only credential.
func (b *Backend) handleLogin2FA(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	c, err := r.Cookie(twoFactorCookie)
	if err != nil || c.Value == "" {
		writeErrCode(w, http.StatusUnauthorized, "sign-in expired, please sign in again", i18n.MsgTotpChallenge)
		return
	}
	hash := sha256Hex(c.Value)
	now := time.Now()
	ch, ok, err := b.Store.LoadLoginChallenge(r.Context(), hash, twoFactorChallengePurp, now)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		clearTwoFactorCookie(w, r)
		writeErrCode(w, http.StatusUnauthorized, "sign-in expired, please sign in again", i18n.MsgTotpChallenge)
		return
	}
	limKey := "2fa:" + strconv.FormatInt(ch.UID, 10)
	if b.Limiter != nil && b.Limiter.Locked(limKey) {
		ra := int(b.Limiter.RetryAfter(limKey).Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(ra))
		writeErrExtras(w, http.StatusTooManyRequests, "too many attempts, try again later",
			i18n.MsgRateLimited, map[string]any{"retry_after_seconds": ra})
		return
	}
	code := strings.TrimSpace(req.Code)
	passed := false
	usedBackup := false
	if code != "" {
		ok, err := b.Store.VerifyTOTP(r.Context(), ch.UID, code, now)
		if err != nil {
			writeInternal(r, w, err)
			return
		}
		passed = ok
		if !ok {
			used, err := b.Store.ConsumeBackupCode(r.Context(), ch.UID,
				totp.HashBackupCode(totp.NormalizeBackupCode(code)))
			if err != nil {
				writeInternal(r, w, err)
				return
			}
			if used {
				passed = true
				usedBackup = true
			}
		}
	}
	if !passed {
		if err := b.Store.BumpLoginChallenge(r.Context(), hash); err != nil {
			slog.Warn("webapi: bump 2fa challenge attempts", "error", err)
		}
		if b.Limiter != nil {
			b.Limiter.Fail(limKey)
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeFail, UID: ch.UID, Detail: "bad_2fa_code"})
		writeErrCode(w, http.StatusUnauthorized, "invalid verification code", i18n.MsgTotpInvalid)
		return
	}
	consumed, err := b.Store.ConsumeLoginChallenge(r.Context(), hash)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !consumed {
		clearTwoFactorCookie(w, r)
		writeErrCode(w, http.StatusUnauthorized, "sign-in expired, please sign in again", i18n.MsgTotpChallenge)
		return
	}
	if b.Limiter != nil {
		b.Limiter.Succeed(limKey)
	}
	clearTwoFactorCookie(w, r)
	detail := "web_2fa"
	if usedBackup {
		detail = "web_2fa_backup_code"
	}
	b.finishLogin(w, r, ch.UID, detail, "")
}

// finishLogin is the shared tail of a successful sign-in (password-only or
// password + second factor): ban check, plugin guard, session, logs, response.
func (b *Backend) finishLogin(w http.ResponseWriter, r *http.Request, uid int64, detail, identifier string) {
	u, err := b.Store.UserByID(r.Context(), uid)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "wrong account or password", i18n.MsgCredentials)
		return
	}
	// A ban (legacy permission = -1) has to refuse the web door too. The admin
	// handler purges the live sessions when a ban lands; this stops the next one.
	perm, err := b.Store.UserPermission(r.Context(), uid)
	if err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeError, UID: uid, Who: u.Nickname, Detail: "permission_read"})
		writeInternal(r, w, err)
		return
	}
	if perm == -1 {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeDenied, UID: uid, Who: u.Nickname, Detail: "banned"})
		writeErrCode(w, http.StatusForbidden, "this account is suspended", i18n.MsgAccountBanned)
		return
	}
	if err := b.checkGuard(r.Context(), "auth.login.check", plugin.EventPayload{
		UserID: uid, PlayerName: u.Nickname, IP: ygg.ClientIP(r),
		Data: map[string]any{"identifier": identifier},
	}); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeDenied, UID: uid, Who: u.Nickname, Detail: "plugin_guard"})
		writeDomain(w, http.StatusForbidden, err, i18n.MsgGuardDenied)
		return
	}
	if err := b.issueSession(w, r, uid); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeError, UID: uid, Who: u.Nickname, Detail: "session_error"})
		writeLogged(r, w, http.StatusInternalServerError, i18n.MsgSessionFailed, "session could not be created, try again", err)
		return
	}
	b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
		Outcome: accesslog.OutcomeOK, UID: uid, Who: u.Nickname, Detail: detail})
	if b.OnUserLifecycle != nil {
		b.OnUserLifecycle(r.Context(), plugin.UserLifecycleEvent{Kind: "logged_in", UserID: uid})
	}
	b.emitEvent(r.Context(), "user.logged_in", plugin.EventPayload{
		UserID: uid, PlayerName: u.Nickname, IP: ygg.ClientIP(r),
	})
	// `permission` is additive: the SPA needs the admin-entry gate right away,
	// and the read the ban check above already did carries it — no second query.
	// `verifyRequired` is additive for the same reason: a player who is
	// actually locked out has to see the explanation on the first screen after
	// 登录, not after clicking something that then 403s. The read behind it is
	// skipped entirely when the gate is off.
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id": uid, "nickname": u.Nickname, "permission": perm,
		"verifyRequired": b.VerifyPending(r.Context(), uid),
	})
}
