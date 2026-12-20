package webapi

// Third-party login host flow (M5). The core owns every security-relevant
// step: state token + PKCE (S256), the callback state/cookie check, single-use
// state consumption, identity parsing, account rules (invite gate, email
// requirement, regs-per-IP cap, registration guard), existing-binding login,
// TOTP step-up, session issuance, notifications and logging. A plugin only
// builds the authorize URL and exchanges the callback code for an identity.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/origingate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/webi18n"
	"skin-nexus/server/internal/ygg"
)

const (
	extStateCookie     = "skin_ext_state"
	extStateCookiePath = "/api/v1/auth/external/"
	extStateTTL        = 10 * time.Minute
	extStateMaxLen     = 128
	extLinkIntent      = "link"
	extLoginIntent     = "login"
)

// externalSubjectRe is the accepted shape of a provider subject: visible ASCII
// without spaces, 1..255 bytes.
var externalSubjectRe = regexp.MustCompile(`^[\x21-\x7e]{1,255}$`)

type externalIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
}

func (b *Backend) externalProviders() []plugin.ExternalProvider {
	if b.ExternalProviders == nil {
		return []plugin.ExternalProvider{}
	}
	list := b.ExternalProviders()
	if list == nil {
		return []plugin.ExternalProvider{}
	}
	return list
}

func (b *Backend) externalProviderEnabled(pluginName, providerID string) bool {
	for _, p := range b.externalProviders() {
		if p.Plugin == pluginName && p.Provider == providerID {
			return true
		}
	}
	return false
}

func (b *Backend) externalProviderLabel(pluginName, providerID string) string {
	for _, p := range b.externalProviders() {
		if p.Plugin == pluginName && p.Provider == providerID && p.Label != "" {
			return p.Label
		}
	}
	return pluginName + "/" + providerID
}

func (b *Backend) externalBaseURL() string {
	base := strings.TrimRight(siteurl.Get(), "/")
	if base == "" {
		base = strings.TrimRight(b.BaseURL, "/")
	}
	return base
}

func (b *Backend) externalRedirectURI(pluginName, providerID string) string {
	base := b.externalBaseURL()
	if base == "" {
		return ""
	}
	return base + "/api/v1/auth/external/" + pluginName + "/" + providerID + "/callback"
}

// logExternalEvent records only plugin, provider, phase, result and duration.
// Callback query strings (they carry code/state), emails and tokens never
// enter the log line.
func logExternalEvent(pluginName, providerID, phase, result string, started time.Time) {
	args := []any{"plugin", pluginName, "provider", providerID, "phase", phase,
		"result", result, "ms", time.Since(started).Milliseconds()}
	if result == "ok" || result == "linked" || result == "login" || result == "twofa" {
		slog.Info("external login", args...)
		return
	}
	slog.Warn("external login", args...)
}

func clearExternalStateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: extStateCookie, Value: "", Path: extStateCookiePath, MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
	})
}

func randomHexBytes(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func sha256Sum(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

// safeNextPath keeps only a same-site relative path; anything absolute,
// protocol-relative, backslash-carrying or control-laden collapses to "".
func safeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 || raw[0] != '/' || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.ContainsAny(raw, "\\\r\n\x00") {
		return ""
	}
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			return ""
		}
	}
	return raw
}

// validExternalRedirectURL accepts https URLs, or http only for local
// development hosts (localhost / 127.0.0.1).
func validExternalRedirectURL(raw string) bool {
	if raw == "" || len(raw) > 4096 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		return h == "localhost" || h == "127.0.0.1"
	}
	return false
}

// parseExternalIdentity validates the map returned by a plugin exchange. A
// missing/invalid optional email becomes "", while a malformed required field
// fails the whole identity.
func parseExternalIdentity(m map[string]any) (externalIdentity, error) {
	var id externalIdentity
	subject, ok := m["subject"].(string)
	if !ok || !externalSubjectRe.MatchString(subject) {
		return id, errors.New("invalid subject")
	}
	id.Subject = subject
	if raw, present := m["email"]; present && raw != nil {
		if e, ok := raw.(string); ok {
			e = strings.ToLower(strings.TrimSpace(e))
			if len(e) <= 255 && mailRe.MatchString(e) {
				id.Email = e
			}
		}
	}
	if raw, present := m["emailVerified"]; present && raw != nil {
		bv, ok := raw.(bool)
		if !ok {
			return id, errors.New("emailVerified must be a boolean")
		}
		id.EmailVerified = bv
	}
	if raw, present := m["displayName"]; present && raw != nil {
		if d, ok := raw.(string); ok {
			d = strings.TrimSpace(d)
			if utf8.RuneCountInString(d) > 255 {
				return id, errors.New("displayName too long")
			}
			id.DisplayName = d
		}
	}
	return id, nil
}

// POST /api/v1/auth/external/{plugin}/{provider}/start {intent?, next?}
// Answers {redirect_url}. Login intent is anonymous; link intent needs a
// session that re-authenticated within the last ten minutes.
func (b *Backend) handleExternalStart(w http.ResponseWriter, r *http.Request) {
	pluginName := r.PathValue("plugin")
	providerID := r.PathValue("provider")
	// The login-intent start carries no session cookie, so cookieOriginGate
	// let it through; any browser-origin evidence it does carry must be same-origin.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		if !origingate.SameOrigin(r) {
			writeErrCode(w, http.StatusForbidden, "origin check failed", i18n.MsgOriginMismatch)
			return
		}
	}
	if !b.externalProviderEnabled(pluginName, providerID) {
		writeErrCode(w, http.StatusNotFound, "this sign-in provider is not available", i18n.MsgExternalProviderUnknown)
		return
	}
	if b.Limiter != nil && !b.Limiter.Allow("ext-ip:"+ygg.ClientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
		return
	}
	var req struct {
		Intent string `json:"intent"`
		Next   string `json:"next"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	intent := strings.TrimSpace(req.Intent)
	if intent == "" {
		intent = extLoginIntent
	}
	var linkUID int64
	switch intent {
	case extLoginIntent:
	case extLinkIntent:
		uid, err := b.currentUser(r)
		if err != nil {
			writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
			return
		}
		if !b.requireRecentAuth(w, r, uid) {
			return
		}
		linkUID = uid
	default:
		writeErrCode(w, http.StatusBadRequest, "unknown intent", i18n.MsgInvalidValue)
		return
	}
	redirectURI := b.externalRedirectURI(pluginName, providerID)
	if redirectURI == "" {
		writeErrCode(w, http.StatusServiceUnavailable, "the site address is not configured", i18n.MsgExternalUnavailable)
		return
	}
	verifierRaw := make([]byte, 48)
	if _, err := rand.Read(verifierRaw); err != nil {
		writeInternal(r, w, err)
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierRaw)
	challenge := base64.RawURLEncoding.EncodeToString(sha256Sum(verifier))
	state := randomHexBytes(32)
	nextPath := ""
	if intent == extLoginIntent {
		nextPath = safeNextPath(req.Next)
	}
	if err := b.Store.CreateExternalState(r.Context(), sha256Hex(state), pluginName, providerID, intent, linkUID, verifier, nextPath, time.Now().Add(extStateTTL)); err != nil {
		writeInternal(r, w, err)
		return
	}
	input := map[string]any{
		"state": state, "codeChallenge": challenge, "codeChallengeMethod": "S256",
		"redirectUri": redirectURI, "intent": intent,
	}
	started := time.Now()
	var target string
	var callErr error
	if b.CallExternalAuthorize == nil {
		callErr = plugin.ErrProviderUnavailable
	} else {
		target, callErr = b.CallExternalAuthorize(r.Context(), pluginName, providerID, input)
	}
	if callErr != nil {
		if errors.Is(callErr, plugin.ErrProviderUnavailable) {
			logExternalEvent(pluginName, providerID, "authorize", "unavailable", started)
			writeErrCode(w, http.StatusServiceUnavailable, "this sign-in provider is not available", i18n.MsgExternalUnavailable)
			return
		}
		logExternalEvent(pluginName, providerID, "authorize", "failed", started)
		writeErrCode(w, http.StatusBadGateway, "the sign-in provider failed to start", i18n.MsgExternalFailed)
		return
	}
	if !validExternalRedirectURL(target) {
		logExternalEvent(pluginName, providerID, "authorize", "invalid_redirect", started)
		writeErrCode(w, http.StatusBadGateway, "the sign-in provider returned an invalid address", i18n.MsgExternalFailed)
		return
	}
	logExternalEvent(pluginName, providerID, "authorize", "ok", started)
	http.SetCookie(w, &http.Cookie{
		Name: extStateCookie, Value: state, Path: extStateCookiePath, MaxAge: int(extStateTTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"redirect_url": target})
}

// GET /api/v1/auth/external/{plugin}/{provider}/callback?code&state&error
// Always answers with a 303 back into the SPA; failures land on
// /login?ext_error=<code>.
func (b *Backend) handleExternalCallback(w http.ResponseWriter, r *http.Request) {
	pluginName := r.PathValue("plugin")
	providerID := r.PathValue("provider")
	started := time.Now()
	// Every callback path ends the PKCE round-trip: the state cookie is
	// single-use and is expired on the way out, success or failure alike.
	clearExternalStateCookie(w, r)
	fail := func(code string) {
		logExternalEvent(pluginName, providerID, "callback", code, started)
		http.Redirect(w, r, "/login?ext_error="+url.QueryEscape(code), http.StatusSeeOther)
	}
	q := r.URL.Query()
	if q.Has("error") {
		logExternalEvent(pluginName, providerID, "callback", "cancelled", started)
		http.Redirect(w, r, "/login?ext_error="+url.QueryEscape(i18n.MsgExternalCancelled), http.StatusSeeOther)
		return
	}
	state := q.Get("state")
	code := q.Get("code")
	cookie, cerr := r.Cookie(extStateCookie)
	if state == "" || len(state) > extStateMaxLen || cerr != nil || cookie.Value == "" ||
		subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		fail(i18n.MsgExternalStateInvalid)
		return
	}
	st, ok, err := b.Store.ConsumeExternalState(r.Context(), sha256Hex(state), time.Now())
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	if !ok || st.Plugin != pluginName || st.Provider != providerID {
		fail(i18n.MsgExternalStateInvalid)
		return
	}
	if code == "" || len(code) > 4096 {
		fail(i18n.MsgExternalFailed)
		return
	}
	if b.CallExternalExchange == nil {
		fail(i18n.MsgExternalUnavailable)
		return
	}
	exStarted := time.Now()
	rawIdent, err := b.CallExternalExchange(r.Context(), pluginName, providerID, map[string]any{
		"code": code, "state": state,
		"redirectUri": b.externalRedirectURI(pluginName, providerID), "codeVerifier": st.Verifier,
	})
	if err != nil {
		if errors.Is(err, plugin.ErrProviderUnavailable) {
			fail(i18n.MsgExternalUnavailable)
			return
		}
		fail(i18n.MsgExternalFailed)
		return
	}
	logExternalEvent(pluginName, providerID, "exchange", "ok", exStarted)
	ident, ierr := parseExternalIdentity(rawIdent)
	if ierr != nil {
		fail(i18n.MsgExternalIdentityInvalid)
		return
	}
	switch st.Intent {
	case extLinkIntent:
		b.finishExternalLink(w, r, st, ident, pluginName, providerID, started, fail)
	case extLoginIntent:
		b.finishExternalLogin(w, r, st, ident, pluginName, providerID, started, fail)
	default:
		fail(i18n.MsgExternalStateInvalid)
	}
}

func (b *Backend) finishExternalLink(w http.ResponseWriter, r *http.Request, st store.ExternalLoginState, ident externalIdentity, pluginName, providerID string, started time.Time, fail func(string)) {
	ctx := r.Context()
	uid, err := b.currentUser(r)
	if err != nil || uid != st.UID {
		fail(i18n.MsgExternalStateInvalid)
		return
	}
	existing, found, err := b.Store.ExternalIdentityBySubject(ctx, pluginName, providerID, ident.Subject)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	if found {
		if existing.UID != uid {
			fail(i18n.MsgExternalBoundElsewhere)
			return
		}
		fail(i18n.MsgExternalAlreadyBound)
		return
	}
	list, err := b.Store.IdentitiesByUser(ctx, uid)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	for _, e := range list {
		if e.Plugin == pluginName && e.Provider == providerID {
			fail(i18n.MsgExternalAlreadyBound)
			return
		}
	}
	_, err = b.Store.InsertExternalIdentity(ctx, store.ExternalIdentity{
		UID: uid, Plugin: pluginName, Provider: providerID, Subject: ident.Subject,
		Email: ident.Email, EmailVerified: ident.EmailVerified, DisplayName: ident.DisplayName,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			if e2, ok, _ := b.Store.ExternalIdentityBySubject(ctx, pluginName, providerID, ident.Subject); ok && e2.UID != uid {
				fail(i18n.MsgExternalBoundElsewhere)
				return
			}
			fail(i18n.MsgExternalAlreadyBound)
			return
		}
		fail(i18n.MsgExternalFailed)
		return
	}
	label := b.externalProviderLabel(pluginName, providerID)
	_ = b.Store.InsertNotification(ctx, uid, store.NotifSecurityExternalLinked, 0, label)
	b.Store.InsertAudit(ctx, uid, "external_identity_link", map[string]any{"plugin": pluginName, "provider": providerID})
	logExternalEvent(pluginName, providerID, "callback", "linked", started)
	http.Redirect(w, r, "/user/profile?ext=linked", http.StatusSeeOther)
}

// uniqueExternalNickname uses the provider's display name when it satisfies
// the site nickname rule and is free, otherwise allocates ext_<8hex>.
func (b *Backend) uniqueExternalNickname(ctx context.Context, display string) (string, error) {
	cand := strings.TrimSpace(display)
	if !nickRe.MatchString(cand) {
		cand = "ext_" + randomHexBytes(4)
	}
	for i := 0; i < 5; i++ {
		taken, err := b.Store.NicknameTaken(ctx, cand)
		if err != nil {
			return "", err
		}
		if !taken {
			return cand, nil
		}
		cand = "ext_" + randomHexBytes(4)
	}
	return "", errors.New("could not allocate a nickname")
}

// registerExternalAccount applies the invite/email/conflict/regs-per-IP/guard
// rules and creates the passwordless user plus its first identity. A non-empty
// failCode is one of the external.* i18n codes to redirect with.
func (b *Backend) registerExternalAccount(ctx context.Context, r *http.Request, pluginName, providerID string, ident externalIdentity) (uid, identID int64, created bool, failCode string) {
	if b.inviteRequired(ctx) {
		return 0, 0, false, i18n.MsgExternalInviteRequired
	}
	if ident.Email == "" {
		return 0, 0, false, i18n.MsgExternalEmailRequired
	}
	if _, err := b.Store.UserByEmail(ctx, ident.Email); err == nil {
		return 0, 0, false, i18n.MsgExternalEmailConflict
	} else if !errors.Is(err, store.ErrNotFound) {
		return 0, 0, false, i18n.MsgExternalFailed
	}
	ip := ygg.ClientIP(r)
	if limit := b.Store.RegsPerIP(ctx); limit > 0 {
		if n, err := b.Store.CountUsersByIP(ctx, ip); err == nil && n >= limit {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
				Outcome: accesslog.OutcomeDenied, Detail: "ip_cap"})
			return 0, 0, false, i18n.MsgExternalRegisterCapped
		}
	}
	nickname, err := b.uniqueExternalNickname(ctx, ident.DisplayName)
	if err != nil {
		return 0, 0, false, i18n.MsgExternalFailed
	}
	if err := b.checkGuard(ctx, "user.registration.check", plugin.EventPayload{
		IP: ip, PlayerName: nickname,
		Data: map[string]any{
			"email": ident.Email, "nickname": nickname,
			"external": map[string]any{"plugin": pluginName, "provider": providerID},
		},
	}); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
			Outcome: accesslog.OutcomeDenied, Who: nickname, Detail: "plugin_guard"})
		return 0, 0, false, i18n.MsgExternalRegisterDenied
	}
	uid, identID, err = b.Store.CreateExternalUserWithIdentity(ctx, ident.Email, nickname, b.MaxChars, ip, store.ExternalIdentity{
		Plugin: pluginName, Provider: providerID, Subject: ident.Subject,
		Email: ident.Email, EmailVerified: ident.EmailVerified, DisplayName: ident.DisplayName,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			// A concurrent callback may have created the same identity first:
			// continue as that binding so the player still gets signed in.
			if e2, ok, _ := b.Store.ExternalIdentityBySubject(ctx, pluginName, providerID, ident.Subject); ok {
				return e2.UID, e2.ID, false, ""
			}
			if _, e3 := b.Store.UserByEmail(ctx, ident.Email); e3 == nil {
				return 0, 0, false, i18n.MsgExternalEmailConflict
			}
		}
		return 0, 0, false, i18n.MsgExternalFailed
	}
	b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
		Outcome: accesslog.OutcomeOK, UID: uid, Who: nickname,
		Detail: "external=" + pluginName + "/" + providerID})
	if b.verificationEnabled(r.Context()) && !ident.EmailVerified {
		b.sendVerificationMailDetached(uid, ident.Email, webi18n.ResolveLang(r))
	}
	if b.OnUserLifecycle != nil {
		b.OnUserLifecycle(ctx, plugin.UserLifecycleEvent{Kind: "registered", UserID: uid})
	}
	b.emitEvent(ctx, "user.registered", plugin.EventPayload{
		UserID: uid, PlayerName: nickname, IP: ip,
		Data: map[string]any{"external": map[string]any{"plugin": pluginName, "provider": providerID}},
	})
	return uid, identID, true, ""
}

func (b *Backend) finishExternalLogin(w http.ResponseWriter, r *http.Request, st store.ExternalLoginState, ident externalIdentity, pluginName, providerID string, started time.Time, fail func(string)) {
	ctx := r.Context()
	existing, found, err := b.Store.ExternalIdentityBySubject(ctx, pluginName, providerID, ident.Subject)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	var uid, identID int64
	if found {
		uid, identID = existing.UID, existing.ID
	} else {
		newUID, newIdentID, _, failCode := b.registerExternalAccount(ctx, r, pluginName, providerID, ident)
		if failCode != "" {
			fail(failCode)
			return
		}
		uid, identID = newUID, newIdentID
	}
	u, err := b.Store.UserByID(ctx, uid)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	perm, err := b.Store.UserPermission(ctx, uid)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	if perm == -1 {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeDenied, UID: uid, Who: u.Nickname, Detail: "banned"})
		fail(i18n.MsgAccountBanned)
		return
	}
	if err := b.checkGuard(ctx, "auth.login.check", plugin.EventPayload{
		UserID: uid, PlayerName: u.Nickname, IP: ygg.ClientIP(r),
		Data: map[string]any{
			"identifier": pluginName + "/" + providerID,
			"external":   map[string]any{"plugin": pluginName, "provider": providerID},
		},
	}); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeDenied, UID: uid, Who: u.Nickname, Detail: "plugin_guard"})
		fail(i18n.MsgGuardDenied)
		return
	}
	if identID > 0 {
		_ = b.Store.TouchExternalLogin(ctx, identID, time.Now())
	}
	enabled, err := b.Store.TOTPEnabled(ctx, uid)
	if err != nil {
		fail(i18n.MsgExternalFailed)
		return
	}
	if enabled {
		tok := randomToken()
		exp := time.Now().Add(twoFactorChallengeTTL)
		if err := b.Store.CreateLoginChallenge(ctx, sha256Hex(tok), uid, twoFactorChallengePurp, exp); err != nil {
			fail(i18n.MsgExternalFailed)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: twoFactorCookie, Value: tok, Path: twoFactorCookiePath, MaxAge: int(twoFactorChallengeTTL.Seconds()),
			HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
		})
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeOK, UID: uid, Who: u.Nickname, Detail: "external_ok_2fa"})
		logExternalEvent(pluginName, providerID, "callback", "twofa", started)
		target := "/login?twofa=1"
		if p := safeNextPath(st.NextPath); p != "" {
			target += "&next=" + url.QueryEscape(p)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if err := b.issueSession(w, r, uid); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeError, UID: uid, Who: u.Nickname, Detail: "session_error"})
		fail(i18n.MsgSessionFailed)
		return
	}
	b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
		Outcome: accesslog.OutcomeOK, UID: uid, Who: u.Nickname, Detail: "external"})
	if b.OnUserLifecycle != nil {
		b.OnUserLifecycle(ctx, plugin.UserLifecycleEvent{Kind: "logged_in", UserID: uid})
	}
	b.emitEvent(ctx, "user.logged_in", plugin.EventPayload{
		UserID: uid, PlayerName: u.Nickname, IP: ygg.ClientIP(r),
		Data: map[string]any{"external": map[string]any{"plugin": pluginName, "provider": providerID}},
	})
	logExternalEvent(pluginName, providerID, "callback", "login", started)
	dest := safeNextPath(st.NextPath)
	if dest == "" {
		dest = "/"
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// GET /api/v1/me/external-identities — the caller's linked provider accounts.
func (b *Backend) handleExternalIdentitiesList(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	list, err := b.Store.IdentitiesByUser(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	type view struct {
		ID          int64      `json:"id"`
		Plugin      string     `json:"plugin"`
		Provider    string     `json:"provider"`
		Label       string     `json:"label"`
		Email       string     `json:"email"`
		DisplayName string     `json:"display_name,omitempty"`
		CreatedAt   time.Time  `json:"created_at"`
		LastLoginAt *time.Time `json:"last_login_at"`
	}
	out := make([]view, 0, len(list))
	for _, e := range list {
		out = append(out, view{
			ID: e.ID, Plugin: e.Plugin, Provider: e.Provider,
			Label: b.externalProviderLabel(e.Plugin, e.Provider),
			Email: e.Email, DisplayName: e.DisplayName,
			CreatedAt: e.CreatedAt, LastLoginAt: e.LastLoginAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// DELETE /api/v1/me/external-identities/{id} — unlink one binding. Refused
// with 409 when it is the account's only way to sign in.
func (b *Backend) handleExternalIdentityUnlink(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad identity id", i18n.MsgBadID)
		return
	}
	label := ""
	if list, err := b.Store.IdentitiesByUser(r.Context(), uid); err == nil {
		for _, e := range list {
			if e.ID == id {
				label = b.externalProviderLabel(e.Plugin, e.Provider)
				break
			}
		}
	}
	switch err := b.Store.DeleteExternalIdentity(r.Context(), uid, id); {
	case errors.Is(err, store.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "binding not found", i18n.MsgExternalIdentityNotFound)
	case errors.Is(err, store.ErrLastLoginMethod):
		writeErrCode(w, http.StatusConflict, "this is your only way to sign in; set a password first", i18n.MsgExternalLastMethod)
	case err != nil:
		writeInternal(r, w, err)
	default:
		if label == "" {
			label = "external"
		}
		_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityExternalUnlinked, 0, label)
		b.Store.InsertAudit(r.Context(), uid, "external_identity_unlink", map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
