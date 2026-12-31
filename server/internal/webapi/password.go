package webapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/mailer"
	"skin-nexus/server/internal/redact"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/webi18n"
	"skin-nexus/server/internal/ygg"
)

// mailPalette bakes the active theme's accent into a letter palette. A nil
// injector (tests, or a build without appearance wired) keeps the default.
func (b *Backend) mailPalette() webi18n.MailPalette {
	if b.ThemePalette == nil {
		return webi18n.DefaultMailPalette()
	}
	return webi18n.PaletteFromTokens(b.ThemePalette())
}

// mailThemeID names the active theme for the test letter's summary ("" = none).
func (b *Backend) mailThemeID() string {
	if b.ThemeID == nil {
		return ""
	}
	return b.ThemeID()
}

// sessionCookieValue returns the caller's raw session token ("" if none).
func sessionCookieValue(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

// handlePasswordChange: POST /api/v1/me/password
// {currentPassword, newPassword}. Legacy semantics (phase2 A2 step 8):
// after a successful change ALL launcher/OIDC authorizations die
// (RevokeUserTokens) — wired via OnPasswordChange in main. The caller's own
// web session stays (they just proved control).
func (b *Backend) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	ok, err := b.Store.VerifyPassword(r.Context(), uid, req.CurrentPassword)
	if err != nil || !ok {
		writeErrCode(w, http.StatusUnauthorized, "current password is incorrect", i18n.MsgCurrentPassword)
		return
	}
	// Passwords may legitimately contain spaces — never trim (review P3:
	// the old TrimSpace silently changed the credential the user typed).
	if len(req.NewPassword) < 8 {
		writeErrCode(w, http.StatusBadRequest, "new password must be at least 8 characters", i18n.MsgPasswordTooShort)
		return
	}
	if req.NewPassword == req.CurrentPassword {
		writeErrCode(w, http.StatusBadRequest, "new password must differ from the current one", i18n.MsgPasswordSame)
		return
	}
	hash, err := auth.HashArgon2id(req.NewPassword)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	// SetPasswordHash writes UNCONDITIONALLY (chain-trace P0: the legacy-
	// guarded RehashPassword is for lazy upgrade ONLY — reusing it here made
	// the change a silent no-op for argon2id users while tokens were still
	// revoked, turning "change password to stop a leak" into an amplifier).
	if err := b.Store.SetPasswordHash(r.Context(), uid, hash); err != nil {
		writeInternal(r, w, err)
		return
	}
	// Kill every yggdrasil token this user holds (join/validate credentials).
	// Failure is non-fatal to the login session but must leave a trace
	// (review P2: silent swallow hid half-done revocations).
	if err := b.Store.InvalidateUserTokens(r.Context(), uid); err != nil {
		b.Store.InsertAudit(r.Context(), uid, "password_change_token_revoke_failed", map[string]any{"error": err.Error()})
	}
	// Launcher/OIDC grants die too (legacy RevokeUserTokens semantics); the
	// hook is panic-shielded so a bad hook can't cut the response after the
	// hash already changed.
	if b.OnPasswordChange != nil {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					b.Store.InsertAudit(r.Context(), uid, "password_change_hook_panic", map[string]any{"panic": fmt.Sprint(rec)})
				}
			}()
			b.OnPasswordChange(uid)
		}()
	}
	// Other web sessions die too (stolen-session hygiene); the caller's own
	// session survives by design.
	if err := b.Store.DeleteUserSessionsExcept(r.Context(), uid, sessionCookieValue(r)); err != nil {
		b.Store.InsertAudit(r.Context(), uid, "password_change_session_purge_failed", map[string]any{"error": err.Error()})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// ---- A1 找回密码 (2026-10-26): forgot / reset pair ----
//
// Threat-model decisions:
//   - No enumeration: forgot answers the same {"ok":true} for known and
//     unknown emails; abuse control is rate limiting, not honesty.
//   - No state oracle: reset collapses unknown / expired / already-used
//     into one 400 message.
//   - Tokens: 32 bytes of crypto/rand, hex-encoded; only the SHA-256 digest
//     is stored; 30-minute TTL on the store clock; single-use atomic consume;
//     only an admitted mail task replaces the user's previous tokens.
//   - A successful reset mirrors handlePasswordChange revocation exactly:
//     yggdrasil tokens die, OIDC/launcher grants die (OnPasswordChange),
//     every web session except the caller's own dies.

const resetTokenTTL = 30 * time.Minute

// smtpConfig resolves the SMTP account per request: panel option wins over
// the env-derived default (same precedence as every other settings key).
// Hot by design — save on the settings panel and the next forgot-password
// already uses it; no restart.
func (b *Backend) smtpConfig(ctx context.Context) *mailer.Config {
	// The rule itself lives in mailer.ConfigFrom so the admin panel's mail
	// status answers the same question the same way.
	return mailer.ConfigFrom(func(key string) string {
		if v, ok, err := b.Store.GetOption(ctx, key); err == nil && ok {
			return v
		}
		return b.SMTPDefaults[key]
	}, b.SiteName)
}

// handleForgotPassword: POST /api/v1/password/forgot {email}
func (b *Backend) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || !mailRe.MatchString(req.Email) {
		writeErrCode(w, http.StatusBadRequest, "email address is not valid", i18n.MsgEmailInvalid)
		return
	}
	// Bot check before the mail limiter: this door can make the station send
	// mail to any address, so it is guarded like register and login.
	if !b.checkCaptcha(w, r) {
		return
	}
	// Sliding-window limits in the shared limiter's key space: per IP stops
	// one host spraying many addresses, per address stops one target being
	// mailed repeatedly. (Allow only — Fail/lockout is for login guessing.)
	if b.Limiter != nil {
		if !b.Limiter.Allow("pwf-ip:"+ygg.ClientIP(r)) ||
			!b.Limiter.Allow("pwf-mail:"+strings.ToLower(req.Email)) {
			writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
			return
		}
	}
	// Config state, not user data: an unconfigured site must say so instead
	// of pretending a mail went out. Identical for every address.
	cfg := b.smtpConfig(r.Context())
	if cfg == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "mail is not configured on this site, contact the owner", i18n.MsgMailNotConfigured)
		return
	}
	uid, err := b.Store.UserByEmail(r.Context(), req.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeInternal(r, w, err)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		// Unknown address: identical shape, no mail, no hint.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeInternal(r, w, err)
		return
	}
	token := hex.EncodeToString(raw[:])
	digest := sha256.Sum256([]byte(token))
	link := strings.TrimRight(b.BaseURL, "/") + "/reset-password?token=" + url.QueryEscape(token)
	// Language and palette are resolved on the request, before the goroutine:
	// reading r inside it would race the handler's return and see a cancelled
	// context. The letter itself is built off the request path.
	lang := webi18n.ResolveLang(r)
	palette := b.mailPalette()
	// A send failure must NOT change the response shape (it would turn SMTP
	// hiccups into an existence oracle), so nothing about this answer depends
	// on the mail — and waiting for it costs the player up to 40s on a wedged
	// host, past the SPA's own 15s abort. Fire it off the request, the way
	// registration already does; the log carries the diagnostic for the
	// operator, who is the only party that can act on it.
	failed := func(parent context.Context, err error) {
		slog.Warn("password-reset mail", "to", redact.Email(req.Email), "error", err)
		audit, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		b.Store.InsertAudit(audit, uid, "password_reset_mail_failed", map[string]any{
			"to": redact.Email(req.Email), "error": err.Error(),
		})
	}
	accepted, err := b.MailTasks.TryGoPrepared(r.Context(), func(ctx context.Context) error {
		return b.Store.CreatePasswordResetToken(ctx, uid, hex.EncodeToString(digest[:]), resetTokenTTL)
	}, func(parent context.Context) {
		subject, text, html := webi18n.ResetMail(lang, cfg.SiteName, link, 30, palette)
		if err := cfg.SendPartContext(parent, mailer.Message{To: req.Email, Subject: subject, Text: text, HTML: html, Lang: lang}); err != nil {
			failed(parent, err)
		}
	})
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !accepted {
		failed(r.Context(), errors.New("mail queue unavailable"))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleResetPassword: POST /api/v1/password/reset {token, password}
func (b *Backend) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	// Cheap pre-filter only — every failure below collapses to the SAME
	// message so the endpoint never says which check failed.
	badLink := "reset link is invalid or expired, request a new one"
	if len(req.Token) != 64 {
		writeErrCode(w, http.StatusBadRequest, badLink, i18n.MsgResetLink)
		return
	}
	if _, err := hex.DecodeString(req.Token); err != nil {
		writeErrCode(w, http.StatusBadRequest, badLink, i18n.MsgResetLink)
		return
	}
	// Password policy mirrors register/change (never trimmed: spaces are
	// legal credential characters).
	if len(req.Password) < 8 {
		writeErrCode(w, http.StatusBadRequest, "password must be at least 8 characters", i18n.MsgPasswordTooShort)
		return
	}
	if b.Limiter != nil && !b.Limiter.Allow("pwr-ip:"+ygg.ClientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
		return
	}
	digest := sha256.Sum256([]byte(req.Token))
	uid, err := b.Store.ConsumePasswordResetToken(r.Context(), hex.EncodeToString(digest[:]))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErrCode(w, http.StatusBadRequest, badLink, i18n.MsgResetLink)
			return
		}
		writeInternal(r, w, err)
		return
	}
	hash, err := auth.HashArgon2id(req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	// SetPasswordHash writes UNCONDITIONALLY (same P0 guard as change).
	if err := b.Store.SetPasswordHash(r.Context(), uid, hash); err != nil {
		writeInternal(r, w, err)
		return
	}
	// Revocation mirrors handlePasswordChange, minus "keep my session": the
	// reset caller is typically not logged in, and a hijacked password must
	// not keep a foothold. A session cookie present here still survives
	// (same hygiene rule as change).
	if err := b.Store.InvalidateUserTokens(r.Context(), uid); err != nil {
		b.Store.InsertAudit(r.Context(), uid, "password_reset_token_revoke_failed", map[string]any{"error": err.Error()})
	}
	if b.OnPasswordChange != nil {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					b.Store.InsertAudit(r.Context(), uid, "password_reset_hook_panic", map[string]any{"panic": fmt.Sprint(rec)})
				}
			}()
			b.OnPasswordChange(uid)
		}()
	}
	if err := b.Store.DeleteUserSessionsExcept(r.Context(), uid, sessionCookieValue(r)); err != nil {
		b.Store.InsertAudit(r.Context(), uid, "password_reset_session_purge_failed", map[string]any{"error": err.Error()})
	}
	b.Store.InsertAudit(r.Context(), uid, "password_reset", map[string]any{"ip": ygg.ClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}
