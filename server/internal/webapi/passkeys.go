package webapi

// Passkeys / WebAuthn (M6): credential management on the profile page and
// discoverable sign-in. The library (go-webauthn) verifies attestation,
// assertion signatures, challenges and origins; the host owns the ceremony
// cookies, the single-use ceremony rows, the sign-counter clone check, the
// last-login-method guard and the login tail.
//
// Passkey sign-in skips the TOTP step, but only because every ceremony
// requires user verification (UV) in addition to possession of the credential.
// go-webauthn only enforces the UV flag when the stored ceremony session says
// VerificationRequired, so both registration and assertion ceremonies request
// it explicitly; a UV-less authenticator must never yield a session.

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/maint"
	"skin-nexus/server/internal/origingate"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

const (
	passkeyCookie       = "skin_pk"
	passkeyCookiePath   = "/api/v1"
	passkeyCeremonyTTL  = 5 * time.Minute
	passkeyRegKind      = "register"
	passkeyLoginKind    = "login"
	passkeyNameMax      = 64
	passkeyTransportMax = 64
)

// passkeyCeremonyData is the JSON stored in passkey_ceremonies.session_json:
// the library's SessionData plus the name chosen when registration began
// (the finish body stays the pure browser attestation JSON).
type passkeyCeremonyData struct {
	Session webauthn.SessionData `json:"session"`
	Name    string               `json:"name,omitempty"`
}

// passkeyUser adapts a site account to webauthn.User. The WebAuthn ID is the
// uid as 8 big-endian bytes: stable for the account's lifetime and present in
// every discoverable assertion's userHandle.
type passkeyUser struct {
	id          []byte
	name        string
	displayName string
	creds       []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte                         { return u.id }
func (u *passkeyUser) WebAuthnName() string                       { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.displayName }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func passkeyUserID(uid int64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(uid))
	return b[:]
}

// passkeyView is the JSON shape the profile page and admin list see.
type passkeyView struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	AAGUID         string     `json:"aaguid,omitempty"`
	Transports     []string   `json:"transports,omitempty"`
}

func passkeyViewOf(p store.Passkey) passkeyView {
	v := passkeyView{
		ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt, LastUsedAt: p.LastUsedAt,
		BackupEligible: p.BackupEligible, BackupState: p.BackupState, AAGUID: p.AAGUID,
	}
	if p.Transports != "" {
		v.Transports = strings.Split(p.Transports, ",")
	}
	return v
}

func (b *Backend) passkeyEnabled(ctx context.Context) bool {
	v, ok, err := b.Store.GetOption(ctx, "passkey_enabled")
	if err != nil || !ok {
		return false
	}
	return maint.Truthy(v)
}

// passkeyRP resolves the relying party from the resolved site URL. The base
// is installed at boot (internal/siteurl); changing site_url needs a restart,
// and credentials stay bound to the hostname they were registered under.
// Returns ok=false when the feature is off or the site URL cannot host
// passkeys (not https, http outside localhost, or an IP literal).
func (b *Backend) passkeyRP(ctx context.Context) (*webauthn.WebAuthn, bool) {
	if !b.passkeyEnabled(ctx) {
		return nil, false
	}
	base := siteurl.Get()
	if base == "" {
		base = b.BaseURL
	}
	rpID, origin, ok := siteurl.PasskeyOrigin(base)
	if !ok {
		return nil, false
	}
	w, err := webauthn.New(&webauthn.Config{
		RPID: rpID, RPDisplayName: b.siteIssuer(ctx), RPOrigins: []string{origin},
	})
	if err != nil {
		slog.Warn("passkey relying party rejected", "rpid", rpID, "error", err)
		return nil, false
	}
	return w, true
}

func passkeyCredentialFromStore(p store.Passkey) (webauthn.Credential, error) {
	var c webauthn.Credential
	if err := json.Unmarshal([]byte(p.PublicKey), &c); err != nil {
		return webauthn.Credential{}, err
	}
	if len(c.ID) == 0 {
		id, err := base64.RawURLEncoding.DecodeString(p.CredentialID)
		if err != nil {
			return webauthn.Credential{}, err
		}
		c.ID = id
	}
	// The column is the canonical counter the clone check compares against.
	c.Authenticator.SignCount = uint32(p.SignCount)
	return c, nil
}

func (b *Backend) loadPasskeyUser(ctx context.Context, uid int64) (*passkeyUser, error) {
	u, err := b.Store.UserByID(ctx, uid)
	if err != nil {
		return nil, err
	}
	list, err := b.Store.PasskeysByUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	creds := make([]webauthn.Credential, 0, len(list))
	for _, p := range list {
		c, err := passkeyCredentialFromStore(p)
		if err != nil {
			slog.Warn("passkey record unreadable; skipped", "uid", uid, "passkey", p.ID, "error", err)
			continue
		}
		creds = append(creds, c)
	}
	name := strings.TrimSpace(u.Nickname)
	if name == "" {
		name = "user-" + strconv.FormatInt(uid, 10)
	}
	return &passkeyUser{id: passkeyUserID(uid), name: name, displayName: name, creds: creds}, nil
}

// normalizePasskeyName trims and collapses whitespace; ok=false means the
// name exceeds 64 characters. An empty result is the caller's to reject or
// replace with a default.
func normalizePasskeyName(raw string) (string, bool) {
	name := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(name) > passkeyNameMax {
		return "", false
	}
	return name, true
}

func formatAAGUID(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if len(b) != 16 {
		return hex.EncodeToString(b)
	}
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func transportsCSV(ts []protocol.AuthenticatorTransport) string {
	seen := map[string]bool{}
	parts := make([]string, 0, len(ts))
	for _, t := range ts {
		s := strings.TrimSpace(string(t))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		parts = append(parts, s)
	}
	out := strings.Join(parts, ",")
	if len(out) > passkeyTransportMax {
		out = out[:passkeyTransportMax]
	}
	return out
}

func setPasskeyCookie(w http.ResponseWriter, r *http.Request, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name: passkeyCookie, Value: tok, Path: passkeyCookiePath,
		MaxAge: int(passkeyCeremonyTTL.Seconds()), HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
	})
}

func clearPasskeyCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: passkeyCookie, Value: "", Path: passkeyCookiePath, MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
	})
}

// passkeyRequestOriginOK mirrors the third-party start rule: browser origin
// evidence, when present, must be same-origin; cookie-less non-browser calls
// without such evidence keep working.
func passkeyRequestOriginOK(r *http.Request) bool {
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		return origingate.SameOrigin(r)
	}
	return true
}

func (b *Backend) writePasskeyDisabled(w http.ResponseWriter) {
	writeErrCode(w, http.StatusForbidden, "passkeys are not enabled on this site", i18n.MsgPasskeyDisabled)
}

// GET /api/v1/me/passkeys — the caller's registered passkeys.
func (b *Backend) handlePasskeysList(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	if _, ok := b.passkeyRP(r.Context()); !ok {
		b.writePasskeyDisabled(w)
		return
	}
	list, err := b.Store.PasskeysByUser(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	out := make([]passkeyView, 0, len(list))
	for _, p := range list {
		out = append(out, passkeyViewOf(p))
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/me/passkeys/register/begin {name} — requires a fresh session
// (recent password proof, like linking an external identity). Stores the
// ceremony and answers the creation options JSON.
func (b *Backend) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	wa, ok := b.passkeyRP(r.Context())
	if !ok {
		b.writePasskeyDisabled(w)
		return
	}
	if !b.requireRecentAuth(w, r, uid) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	name, ok := normalizePasskeyName(req.Name)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "passkey name is limited to 64 characters", i18n.MsgTooLong)
		return
	}
	if name == "" {
		name = "Passkey"
	}
	pu, err := b.loadPasskeyUser(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	creation, session, err := wa.BeginRegistration(pu,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(webauthn.Credentials(pu.creds).CredentialDescriptors()),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
	)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	payload, err := json.Marshal(passkeyCeremonyData{Session: *session, Name: name})
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	tok := randomToken()
	if err := b.Store.CreatePasskeyCeremony(r.Context(), sha256Hex(tok), uid, passkeyRegKind,
		string(payload), time.Now().Add(passkeyCeremonyTTL)); err != nil {
		writeInternal(r, w, err)
		return
	}
	setPasskeyCookie(w, r, tok)
	writeJSON(w, http.StatusOK, creation)
}

// POST /api/v1/me/passkeys/register/finish — body is the browser attestation
// JSON; the ceremony cookie is consumed exactly once.
func (b *Backend) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	wa, ok := b.passkeyRP(r.Context())
	if !ok {
		b.writePasskeyDisabled(w)
		return
	}
	c, err := r.Cookie(passkeyCookie)
	if err != nil || c.Value == "" {
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	clearPasskeyCookie(w, r)
	cer, ok, err := b.Store.ConsumePasskeyCeremony(r.Context(), sha256Hex(c.Value), passkeyRegKind, time.Now())
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok || cer.UID != uid {
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	var data passkeyCeremonyData
	if err := json.Unmarshal([]byte(cer.Session), &data); err != nil {
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	pu, err := b.loadPasskeyUser(r.Context(), uid)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	cred, err := wa.FinishRegistration(pu, data.Session, r)
	if err != nil {
		slog.Warn("passkey registration rejected", "uid", uid, "error", err)
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeFail, UID: uid, Detail: "passkey_register"})
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	if len(cred.ID) == 0 {
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	credID := base64.RawURLEncoding.EncodeToString(cred.ID)
	if len(credID) > 255 {
		writeErrCode(w, http.StatusBadRequest, "passkey registration could not be verified", i18n.MsgPasskeyVerifyFailed)
		return
	}
	blob, err := json.Marshal(cred)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	name, ok := normalizePasskeyName(data.Name)
	if !ok || name == "" {
		name = "Passkey"
	}
	pk := store.Passkey{
		UID: uid, CredentialID: credID, PublicKey: string(blob),
		SignCount: int64(cred.Authenticator.SignCount),
		AAGUID:    formatAAGUID(cred.Authenticator.AAGUID),
		Name:      name, Transports: transportsCSV(cred.Transport),
		BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState,
	}
	id, err := b.Store.CreatePasskey(r.Context(), pk)
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeErrCode(w, http.StatusConflict, "this passkey is already registered", i18n.MsgPasskeyDuplicate)
			return
		}
		writeInternal(r, w, err)
		return
	}
	_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityPasskeyAdded, 0, pk.Name)
	b.Store.InsertAudit(r.Context(), uid, "passkey_register", map[string]any{"id": id, "name": pk.Name})
	pk.ID = id
	pk.CreatedAt = time.Now().UTC()
	writeJSON(w, http.StatusCreated, passkeyViewOf(pk))
}

// PATCH /api/v1/me/passkeys/{id} {name} — rename one credential.
func (b *Backend) handlePasskeyRename(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	if _, ok := b.passkeyRP(r.Context()); !ok {
		b.writePasskeyDisabled(w)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad passkey id", i18n.MsgBadID)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	name, ok := normalizePasskeyName(req.Name)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "passkey name is limited to 64 characters", i18n.MsgTooLong)
		return
	}
	if name == "" {
		writeErrCode(w, http.StatusBadRequest, "passkey name is required", i18n.MsgMissingField)
		return
	}
	switch err := b.Store.RenamePasskey(r.Context(), uid, id, name); {
	case errors.Is(err, store.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "passkey not found", i18n.MsgPasskeyNotFound)
	case err != nil:
		writeInternal(r, w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "name": name})
	}
}

// DELETE /api/v1/me/passkeys/{id} — remove one credential; refused with 409
// when the account would have no way to sign in left.
func (b *Backend) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	if _, ok := b.passkeyRP(r.Context()); !ok {
		b.writePasskeyDisabled(w)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad passkey id", i18n.MsgBadID)
		return
	}
	name := ""
	if list, err := b.Store.PasskeysByUser(r.Context(), uid); err == nil {
		for _, p := range list {
			if p.ID == id {
				name = p.Name
				break
			}
		}
	}
	switch err := b.Store.DeletePasskey(r.Context(), uid, id); {
	case errors.Is(err, store.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "passkey not found", i18n.MsgPasskeyNotFound)
	case errors.Is(err, store.ErrLastLoginMethod):
		writeErrCode(w, http.StatusConflict, "this is your only way to sign in; set a password or add another sign-in method first", i18n.MsgPasskeyLastMethod)
	case err != nil:
		writeInternal(r, w, err)
	default:
		if name == "" {
			name = "passkey"
		}
		_ = b.Store.InsertNotification(r.Context(), uid, store.NotifSecurityPasskeyRemoved, 0, name)
		b.Store.InsertAudit(r.Context(), uid, "passkey_delete", map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// POST /api/v1/login/passkey/begin — open route: anonymous discoverable login
// challenge, IP rate-limited, stored as a ceremony row behind the skin_pk
// cookie.
func (b *Backend) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wa, ok := b.passkeyRP(ctx)
	if !ok {
		b.writePasskeyDisabled(w)
		return
	}
	if !passkeyRequestOriginOK(r) {
		writeErrCode(w, http.StatusForbidden, "origin check failed", i18n.MsgOriginMismatch)
		return
	}
	ip := ygg.ClientIP(r)
	failKey := "pk:" + ip
	if b.Limiter != nil {
		if b.Limiter.Locked(failKey) {
			ra := int(b.Limiter.RetryAfter(failKey).Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(ra))
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
				Outcome: accesslog.OutcomeDenied, Detail: "passkey_locked"})
			writeErrExtras(w, http.StatusTooManyRequests, "too many attempts, try again later",
				i18n.MsgRateLimited, map[string]any{"retry_after_seconds": ra})
			return
		}
		if !b.Limiter.Allow("pk-ip:" + ip) {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
				Outcome: accesslog.OutcomeDenied, Detail: "passkey_rate_limited"})
			writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
			return
		}
	}
	assertion, session, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	payload, err := json.Marshal(passkeyCeremonyData{Session: *session})
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	tok := randomToken()
	if err := b.Store.CreatePasskeyCeremony(ctx, sha256Hex(tok), 0, passkeyLoginKind,
		string(payload), time.Now().Add(passkeyCeremonyTTL)); err != nil {
		writeInternal(r, w, err)
		return
	}
	setPasskeyCookie(w, r, tok)
	writeJSON(w, http.StatusOK, assertion)
}

// POST /api/v1/login/passkey/finish — verify the assertion against the stored
// credential, refuse a sign counter that did not advance (clone signal),
// persist the new counter / last-used time and issue the session. Passkey
// sign-in skips the TOTP step only for UV-verified assertions: the ceremony
// requires UV, so the library refuses an assertion whose authenticator did
// not verify the user (no session is issued in that case).
func (b *Backend) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wa, ok := b.passkeyRP(ctx)
	if !ok {
		b.writePasskeyDisabled(w)
		return
	}
	if !passkeyRequestOriginOK(r) {
		writeErrCode(w, http.StatusForbidden, "origin check failed", i18n.MsgOriginMismatch)
		return
	}
	ip := ygg.ClientIP(r)
	failKey := "pk:" + ip
	fail := func(detail string, who string) {
		if b.Limiter != nil {
			b.Limiter.Fail(failKey)
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeFail, Who: who, Detail: detail})
		writeErrCode(w, http.StatusUnauthorized, "passkey verification failed", i18n.MsgPasskeyVerifyFailed)
	}
	c, err := r.Cookie(passkeyCookie)
	if err != nil || c.Value == "" {
		fail("passkey_challenge", "")
		return
	}
	clearPasskeyCookie(w, r)
	cer, ok, err := b.Store.ConsumePasskeyCeremony(ctx, sha256Hex(c.Value), passkeyLoginKind, time.Now())
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if !ok {
		fail("passkey_challenge", "")
		return
	}
	var data passkeyCeremonyData
	if err := json.Unmarshal([]byte(cer.Session), &data); err != nil {
		fail("passkey_challenge", "")
		return
	}
	var matched struct {
		UID int64
		ID  int64
	}
	handler := func(rawID, _ []byte) (webauthn.User, error) {
		credID := base64.RawURLEncoding.EncodeToString(rawID)
		pk, found, err := b.Store.PasskeyByCredentialID(ctx, credID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("unknown credential")
		}
		pu, err := b.loadPasskeyUser(ctx, pk.UID)
		if err != nil {
			return nil, err
		}
		matched.UID = pk.UID
		matched.ID = pk.ID
		return pu, nil
	}
	_, cred, err := wa.FinishPasskeyLogin(handler, data.Session, r)
	if err != nil {
		slog.Warn("passkey login rejected", "ip", ip, "error", err)
		fail("passkey_verify", "")
		return
	}
	if matched.UID == 0 || matched.ID == 0 {
		fail("passkey_verify", "")
		return
	}
	uid := matched.UID
	if cred.Authenticator.CloneWarning {
		slog.Warn("passkey sign counter did not advance", "uid", uid, "passkey", matched.ID)
		b.Store.InsertAudit(ctx, uid, "passkey_clone_detected", map[string]any{"id": matched.ID})
		if b.Limiter != nil {
			b.Limiter.Fail(failKey)
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeDenied, UID: uid, Detail: "passkey_clone"})
		writeErrCode(w, http.StatusUnauthorized, "passkey verification failed", i18n.MsgPasskeyVerifyFailed)
		return
	}
	updated, err := json.Marshal(cred)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if err := b.Store.UpdatePasskeyAfterLogin(ctx, matched.ID, int64(cred.Authenticator.SignCount),
		cred.Flags.BackupState, string(updated), time.Now()); err != nil {
		writeInternal(r, w, err)
		return
	}
	if b.Limiter != nil {
		b.Limiter.Succeed(failKey)
	}
	b.finishLogin(w, r, uid, "passkey", "passkey")
}
