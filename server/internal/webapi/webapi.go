// Package webapi serves the SkinNexus SPA backend: registration, login
// (web session cookie), profile, texture upload, player management.
//
// All responses are JSON except texture file serving. Errors use
// {"error": "<code>", "message": "<english sentence>", "code": "<code>"} —
// internal/i18n owns the code namespace, internal/errorgate keeps every call
// site honest, and web/src/errors.js translates the code through the language
// packs. Distinct from the Yggdrasil legacy shape (frozen in the ygg package).
package webapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/announce"
	"skin-nexus/server/internal/appearance"
	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/indexnow"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/maint"
	"skin-nexus/server/internal/origingate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/redact"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/texture"
	"skin-nexus/server/internal/union"
	"skin-nexus/server/internal/webi18n"
	"skin-nexus/server/internal/ygg"
)

var (
	nickRe = regexp.MustCompile(`^[A-Za-z0-9_一-龥]{2,24}$`)
	mailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// Backend bundles dependencies for the web API.
type Backend struct {
	Store    *store.Mysql
	Textures *texture.Store
	// RequireInvite forces invitationCode at registration
	// (SKIN_INVITE_REQUIRED). Default off = optional code, validated and
	// burned when supplied (legacy live semantics: required + "invitation code is required").
	RequireInvite bool
	// OnPasswordChange fires after a successful password change (main wires
	// OIDC grant revocation — legacy RevokeUserTokens semantics). It returns
	// an error so a failed revocation is surfaced instead of answered as
	// success (audit #9).
	OnPasswordChange func(uid int64) error
	// Limiter protects login/register from guessing (nil = off; main wires
	// settings-panel thresholds; IP window + identifier failure lockout).
	Limiter  *ratelimit.Limiter
	Ygg      *ygg.Service
	MaxChars int // per-user player limit

	// A1 找回密码 (2026-10-26): mail transport + link base. SMTPDefaults
	// carries env-derived fallbacks for the panel keys (option wins per
	// request — smtpConfig reads both); empty smtp_host anywhere = feature
	// off. BaseURL builds the emailed /reset-password link; SiteName the
	// mail subject.
	SMTPDefaults map[string]string
	BaseURL      string
	SiteName     string
	// SetupToken guards the install wizard while the site still has no accounts.
	// Empty means the wizard is open to whoever POSTs first, which is exactly the
	// window a freshly exposed container sits in; main sets it on every such boot.
	SetupToken string
	// VerificationEnabled reports whether the site enforces email verification
	// at join right now (options panel, per request). main wires the same
	// resolver the Yggdrasil gate uses, so the register flow mails a link
	// exactly when a missing flag would lock the player out.
	VerificationEnabled func(ctx context.Context) bool
	// VerifyGrace reads option `email_verify_grace_days` at request time. main
	// wires the same closure the Yggdrasil gate uses, so a grace period can
	// never mean "graceful" in the launcher and "blocked" in the panel.
	// Nil = enforce immediately.
	VerifyGrace func(ctx context.Context) time.Duration
	// OIDCEnabled reports whether the OIDC provider (and its /api/v1/oidc/*
	// routes) exists on this deployment. The SPA gates the authorized-apps and
	// device pages on it: without the flag those pages are offered but answer
	// 404. main wires cfg.OIDCEnabled — same source as the provider mount.
	OIDCEnabled bool
	// ServerAccessEnabled reports the live optional-module gate. The SPA uses
	// this public capability to show /servers as unavailable while still
	// serving its shell; nil keeps the default-off behavior.
	ServerAccessEnabled func() bool
	// Appearance supplies the public footer config (nil = default credit).
	Appearance *appearance.Engine
	// ThemePalette / ThemeID bake the active theme into outgoing mail (nil =
	// default palette / no theme). main wires closures over the appearance
	// engine so mail never depends on the theme registry directly.
	ThemePalette func() map[string]string
	ThemeID      func() string

	// Access is the observability sidecar (nil = off): web login/register
	// and inbound Union traffic lines for the admin panel. Best-effort —
	// a failed log write never changes an HTTP response.
	Access *accesslog.Logger

	// Plugin host hooks (v0.3.0, nil = no plugins, all fail-open).
	TextureURL        func(ctx context.Context, hash, url, typ string) string
	ProfileFilter     func(ctx context.Context, p *plugin.UserProfileFilter)
	OnTextureUploaded func(ctx context.Context, e plugin.TextureUploadedEvent)
	OnUserLifecycle   func(ctx context.Context, e plugin.UserLifecycleEvent)
	// Account is the shared character/texture service (nil = legacy paths off).
	Account *account.Service
	// IndexNow records public detail-page changes in the submit ledger and
	// attempts them asynchronously (nil = off; main wires the dispatcher, whose
	// client Enabled resolver backs the settings-panel toggle).
	IndexNow *indexnow.Dispatcher
	// Background workers owned by the fork's bounded job runner.
	MailTasks, UnionTasks *jobs.Background
	// v2 generic events/guards (nil = no plugins).
	CheckGuard func(ctx context.Context, kind string, p plugin.EventPayload) error
	OnEvent    func(ctx context.Context, kind string, p plugin.EventPayload)
	PluginUI   func() []plugin.UI
	// PluginHostInfo feeds capability/slot discovery to the SPA (nil = none).
	PluginHostInfo func() plugin.HostInfo
	// PluginFormData validates host-rendered plugin form fields (nil = none).
	PluginFormData func(formID string, data map[string]any) (map[string]any, error)
	// External login (M5): enabled plugin providers and the two calls into
	// their JS. Nil = no providers; start answers provider_unknown/unavailable.
	ExternalProviders     func() []plugin.ExternalProvider
	CallExternalAuthorize func(ctx context.Context, pluginName, providerID string, input map[string]any) (string, error)
	CallExternalExchange  func(ctx context.Context, pluginName, providerID string, input map[string]any) (map[string]any, error)

	// union is the MUA Union hub client (nil or disabled -> no /api/v1/union/*
	// routes exist at all: zero surface for non-alliance deployments).
	union    atomic.Pointer[union.Outbound]
	unionSrv *unionServerCache
	// unionLevel caches the hub's security-level verdict for this station so one
	// page open is not two hub calls (see unionLevelCache in union_user.go).
	unionLevel *unionLevelCache
	// memberNames fills peer display names into the hub server list from this
	// station, in the background, through the guarded outbound client (nil = off).
	memberNames *union.MemberNames
}

func (b *Backend) checkGuard(ctx context.Context, kind string, p plugin.EventPayload) error {
	if b.CheckGuard == nil {
		return nil
	}
	return b.CheckGuard(ctx, kind, p)
}

func (b *Backend) emitEvent(ctx context.Context, kind string, p plugin.EventPayload) {
	if b.OnEvent != nil {
		b.OnEvent(ctx, kind, p)
	}
}

// pluginFormData decodes {"<plugin>":{...}} and validates it against enabled
// plugins that declare formID. An empty payload still returns defaults/errors
// so required plugin fields hold for API clients too.
func (b *Backend) pluginFormData(formID string, raw map[string]json.RawMessage) (map[string]any, error) {
	if b.PluginFormData == nil {
		return nil, nil
	}
	data := make(map[string]any, len(raw))
	for name, v := range raw {
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			return nil, &plugin.FormFieldError{Plugin: name, Message: "invalid JSON"}
		}
		data[name] = val
	}
	return b.PluginFormData(formID, data)
}

func (b *Backend) pluginFormDataJSON(formID, rawJSON string) (map[string]any, error) {
	if b.PluginFormData == nil {
		return nil, nil
	}
	if len(rawJSON) > plugin.MaxPluginFormBytes {
		return nil, &plugin.FormFieldError{Message: "pluginData is too large"}
	}
	raw := map[string]json.RawMessage{}
	if strings.TrimSpace(rawJSON) != "" {
		if err := json.Unmarshal([]byte(rawJSON), &raw); err != nil {
			return nil, &plugin.FormFieldError{Message: "pluginData must be a JSON object"}
		}
	}
	return b.pluginFormData(formID, raw)
}

func writePluginFormError(w http.ResponseWriter, err error) {
	var fe *plugin.FormFieldError
	if errors.As(err, &fe) {
		// `plugin` and `field` are the contract the register form reads to put
		// the message next to the right input.
		writeErrBody(w, http.StatusBadRequest, i18n.MsgPluginForm, fe,
			map[string]any{"plugin": fe.Plugin, "field": fe.Field})
		return
	}
	// Not a field error: the plugin runtime itself failed. Its text is a Go
	// error for the log, not a sentence for the user.
	slog.Warn("plugin form check failed", "error", err)
	writeErrCode(w, http.StatusBadRequest, "plugin data rejected", i18n.MsgPluginForm)
}

// writeAccountErr answers with the status and envelope the service itself
// defines. The mapping lives on account.Error so the management surface cannot
// drift away from this one.
func writeAccountErr(w http.ResponseWriter, err *account.Error) {
	writeJSON(w, err.Status(), err.Body())
}

// The queue owns accepted work. A synchronous rejection still uses the
// originating caller's remaining budget. Keep the literal
// InsertAudit actions in each caller for the bilingual audit inventory.
func (b *Backend) announceProfile(ctx context.Context, uuid string, send func(context.Context) error, failed func(context.Context, error)) {
	report := func(parent context.Context, err error) {
		budget := 2 * time.Second
		if deadline, ok := parent.Deadline(); ok {
			// Leave time for the committed mutation to return its result.
			budget = min(budget, time.Until(deadline)/2)
		}
		ctx, cancel := context.WithTimeout(parent, budget)
		defer cancel()
		failed(ctx, err)
	}
	if !b.UnionTasks.TryGoOrdered([]string{uuid}, func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		err := send(ctx)
		cancel()
		if err != nil {
			report(parent, err)
		}
	}) {
		report(ctx, errors.New("union sync queue unavailable"))
	}
}

// SyncProfileCreate announces a new profile to the Union hub (shared by the web
// handler and the account service).
func (b *Backend) SyncProfileCreate(ctx context.Context, uuid, name string) {
	out := b.union.Load()
	if !out.Enabled() {
		return
	}
	b.announceProfile(ctx, uuid, func(ctx context.Context) error { return out.SyncProfileCreate(ctx, uuid, name) }, func(audit context.Context, err error) {
		b.Store.InsertAudit(audit, 0, "union_sync_create_failed",
			map[string]interface{}{"uuid": uuid, "name": name, "error": err.Error()})
		slog.Warn("union sync create failed", "uuid", uuid, "name", name, "error", err)
	})
}

// SyncProfileRename announces a rename under the uuid that did not move.
func (b *Backend) SyncProfileRename(ctx context.Context, uuid, name string) {
	out := b.union.Load()
	if !out.Enabled() {
		return
	}
	b.announceProfile(ctx, uuid, func(ctx context.Context) error { return out.SyncProfileRename(ctx, uuid, name) }, func(audit context.Context, err error) {
		b.Store.InsertAudit(audit, 0, "union_sync_rename_failed",
			map[string]interface{}{"uuid": uuid, "name": name, "error": err.Error()})
		slog.Warn("union sync rename failed", "uuid", uuid, "name", name, "error", err)
	})
}

// SyncDeletedAccount submits one post-commit batch for both deletion paths.
// One account needs only one queue slot. Each mapping has its own timeout.
func (b *Backend) SyncDeletedAccount(uid int64, players [][2]string) {
	unionOut := b.union.Load()
	if len(players) == 0 || !unionOut.Enabled() {
		return
	}
	keys := make([]string, len(players))
	for i, p := range players {
		keys[i] = p[0]
	}
	if !b.UnionTasks.TryGoOrdered(keys, func(parent context.Context) {
		for _, p := range players {
			if parent.Err() != nil {
				slog.Warn("union sync delete interrupted", "uid", uid)
				return
			}
			uuid, name := p[0], p[1]
			ctx, cancel := context.WithTimeout(parent, 5*time.Second)
			err := unionOut.SyncProfileDelete(ctx, uuid)
			cancel()
			if err != nil {
				audit, finish := context.WithTimeout(parent, 2*time.Second)
				b.Store.InsertAudit(audit, 0, "union_sync_delete_failed",
					map[string]interface{}{"uid": uid, "uuid": uuid, "name": name, "error": err.Error()})
				finish()
				slog.Warn("union sync delete failed", "uid", uid, "uuid", uuid, "name", name, "error", err)
			}
		}
	}) {
		slog.Warn("union sync delete queue unavailable", "uid", uid, "profiles", len(players))
		audit, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.Store.InsertAudit(audit, 0, "union_sync_delete_failed", map[string]any{"uid": uid, "error": "union sync queue unavailable"})
	}
}

// SyncProfileDelete retires a profile the hub is still publishing for us.
func (b *Backend) SyncProfileDelete(ctx context.Context, uuid, name string) {
	out := b.union.Load()
	if !out.Enabled() {
		return
	}
	b.announceProfile(ctx, uuid, func(ctx context.Context) error { return out.SyncProfileDelete(ctx, uuid) }, func(audit context.Context, err error) {
		b.Store.InsertAudit(audit, 0, "union_sync_delete_failed",
			map[string]interface{}{"uuid": uuid, "name": name, "error": err.Error()})
		slog.Warn("union sync delete failed", "uuid", uuid, "name", name, "error", err)
	})
}

// webAccessLog records a web-side entry with the request's IP/UA attached
// (nil-safe through the logger).
//
// The capture it attaches is the diagnostic-mode detail row: the browser's
// web-session token is named here (it travels in a cookie, so the middleware
// cannot see it), and accesslog.Logger drops the whole capture unless the
// super-admin window is open. With the window closed this records exactly what
// it recorded before — the access_logs summary line and nothing else.
func (b *Backend) webAccessLog(r *http.Request, e accesslog.Entry) {
	if b.Access == nil {
		return
	}
	e.IP = ygg.ClientIP(r)
	e.UA = r.UserAgent()
	if e.Capture == nil {
		e.Capture = accesslog.Attach(r)
	}
	if e.Capture != nil && e.Capture.Credential == "" {
		if c, err := r.Cookie(sessionCookie); err == nil {
			e.Capture.Credential = c.Value
		}
	}
	b.Access.Log(r.Context(), e)
}

// inviteRequired resolves the register gate per request: options-panel value
// (`invite_required`) wins when set, otherwise the env-derived static default.
func (b *Backend) inviteRequired(ctx context.Context) bool {
	if v, ok, err := b.Store.GetOption(ctx, "invite_required"); err == nil && ok {
		return v == "1" || v == "true"
	}
	return b.RequireInvite
}

func New(st *store.Mysql, ts *texture.Store, yggSvc *ygg.Service) *Backend {
	return &Backend{Store: st, Textures: ts, Ygg: yggSvc, MaxChars: 3}
}

const sessionCookie = "skin_session"

// Handler mounts all /api/v1 routes.
func (b *Backend) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/register", b.handleRegister)
	mux.HandleFunc("POST /api/v1/login", b.handleLogin)
	// Second step of a password sign-in when TOTP is confirmed; open route.
	mux.HandleFunc("POST /api/v1/login/2fa", b.handleLogin2FA)
	// Passkeys (M6): discoverable login begin/finish are open auth routes like
	// /login and /login/2fa; credential management is session-scoped.
	mux.HandleFunc("POST /api/v1/login/passkey/begin", b.handlePasskeyLoginBegin)
	mux.HandleFunc("POST /api/v1/login/passkey/finish", b.handlePasskeyLoginFinish)
	mux.HandleFunc("GET /api/v1/me/passkeys", b.handlePasskeysList)
	mux.HandleFunc("POST /api/v1/me/passkeys/register/begin", b.handlePasskeyRegisterBegin)
	mux.HandleFunc("POST /api/v1/me/passkeys/register/finish", b.handlePasskeyRegisterFinish)
	mux.HandleFunc("PATCH /api/v1/me/passkeys/{id}", b.handlePasskeyRename)
	mux.HandleFunc("DELETE /api/v1/me/passkeys/{id}", b.handlePasskeyDelete)
	// Third-party login (M5): provider start + callback are open auth routes
	// (see webGateExemptPrefix); identity management is session-scoped.
	mux.HandleFunc("POST /api/v1/auth/external/{plugin}/{provider}/start", b.handleExternalStart)
	mux.HandleFunc("GET /api/v1/auth/external/{plugin}/{provider}/callback", b.handleExternalCallback)
	mux.HandleFunc("GET /api/v1/me/external-identities", b.handleExternalIdentitiesList)
	mux.HandleFunc("DELETE /api/v1/me/external-identities/{id}", b.handleExternalIdentityUnlink)
	mux.HandleFunc("POST /api/v1/logout", b.handleLogout)
	mux.HandleFunc("GET /api/v1/me", b.handleMe)
	mux.HandleFunc("GET /api/v1/plugins/ui", b.handlePluginUI)
	mux.HandleFunc("GET /api/v1/me/textures", b.handleListTextures)
	mux.HandleFunc("POST /api/v1/me/textures", b.handleUploadTexture)
	mux.HandleFunc("DELETE /api/v1/me/textures/{tid}", b.handleTextureDeleteSelf)
	mux.HandleFunc("GET /api/v1/me/players", b.handleListPlayers)
	mux.HandleFunc("POST /api/v1/me/players", b.handleCreatePlayer)
	mux.HandleFunc("PUT /api/v1/me/players/{id}/skin", b.handleSetSkin)
	mux.HandleFunc("PUT /api/v1/me/players/{id}/cape", b.handleSetCape)
	mux.HandleFunc("POST /api/v1/me/password", b.handlePasswordChange)
	// Account security (M3): TOTP enrollment, backup codes, re-auth and the
	// login-device list. All session-scoped (never in the verification gate's
	// open list).
	mux.HandleFunc("POST /api/v1/me/2fa/setup", b.handleTOTPSetup)
	mux.HandleFunc("POST /api/v1/me/2fa/enable", b.handleTOTPEnable)
	mux.HandleFunc("POST /api/v1/me/2fa/disable", b.handleTOTPDisable)
	mux.HandleFunc("POST /api/v1/me/2fa/backup-codes", b.handleTOTPBackupCodes)
	mux.HandleFunc("POST /api/v1/me/reauth", b.handleReauth)
	mux.HandleFunc("GET /api/v1/me/sessions", b.handleSessionsList)
	mux.HandleFunc("DELETE /api/v1/me/sessions/{id}", b.handleSessionRevoke)
	mux.HandleFunc("POST /api/v1/me/sessions/revoke-others", b.handleSessionsRevokeOthers)
	// A1 找回密码: forgot is enumeration-safe (always 200 when configured);
	// reset consumes the single-use token and mirrors change's revocation.
	mux.HandleFunc("POST /api/v1/password/forgot", b.handleForgotPassword)
	mux.HandleFunc("POST /api/v1/password/reset", b.handleResetPassword)
	// 邮箱验证 (2026-11-02): verify is session-scoped — the mail can only ever
	// go to the signed-in account's own address — and confirm is token-only so
	// the link works from the device the player opened it on.
	mux.HandleFunc("POST /api/v1/email/verify", b.handleEmailVerifyRequest)
	mux.HandleFunc("POST /api/v1/email/confirm", b.handleEmailVerifyConfirm)
	// 站内通知 (2026-11-02): pull-only inbox; the unread badge rides along on
	// /me rather than polling.
	mux.HandleFunc("GET /api/v1/me/notifications", b.handleNotificationsList)
	mux.HandleFunc("POST /api/v1/me/notifications/read", b.handleNotificationMarkRead)
	mux.HandleFunc("GET /api/v1/me/reports", b.handleMyReportsList)
	// User-center self-service (A 级批次): profile edit / account delete /
	// avatar / own-player rename+delete — ownership-gated, blessing parity.
	mux.HandleFunc("PUT /api/v1/me/profile", b.handleProfileUpdate)
	mux.HandleFunc("DELETE /api/v1/me", b.handleAccountDelete)
	mux.HandleFunc("PUT /api/v1/me/avatar", b.handleAvatarSet)
	mux.HandleFunc("DELETE /api/v1/me/avatar", b.handleAvatarReset)
	mux.HandleFunc("PUT /api/v1/me/players/{id}/name", b.handlePlayerRename)
	mux.HandleFunc("DELETE /api/v1/me/players/{id}", b.handlePlayerDeleteSelf)
	mux.HandleFunc("GET /api/v1/me/closet", b.handleClosetList)
	mux.HandleFunc("GET /api/v1/me/wearable", b.handleMyWearable)
	mux.HandleFunc("POST /api/v1/me/closet", b.handleClosetAdd)
	mux.HandleFunc("PUT /api/v1/me/closet/{id}", b.handleClosetRename)
	mux.HandleFunc("DELETE /api/v1/me/closet/{id}", b.handleClosetRemove)
	// Skinlib (public texture library). Like = closet add per blessing
	// semantics (user_closet is the likers pivot, Texture.php:65).
	mux.HandleFunc("GET /api/v1/skinlib", b.handleSkinlibList)
	mux.HandleFunc("POST /api/v1/skinlib/{tid}/like", b.handleSkinlibLike)
	mux.HandleFunc("DELETE /api/v1/skinlib/{tid}/like", b.handleSkinlibUnlike)
	mux.HandleFunc("PATCH /api/v1/skinlib/{tid}", b.handleSkinlibPatch)
	mux.HandleFunc("POST /api/v1/skinlib/{tid}/report", b.handleTextureReport)
	// Site announcement (blessing parity): public read, admin-edited via
	// the settings panel (option `announcement`). Markdown source; the
	// response carries both the raw text and server-sanitized HTML.
	mux.HandleFunc("GET /api/v1/announcement", b.handleAnnouncement)
	// Install wizard (empty-DB init): state-gated, one-way door after done.
	mux.HandleFunc("GET /api/v1/setup/status", b.handleSetupStatus)
	mux.HandleFunc("POST /api/v1/setup", b.handleSetup)
	// Public site capabilities: lets the register/forgot forms follow the
	// deployment's real configuration (invite field required vs absent,
	// email field + forgot flow available vs hidden). Config state only —
	// both flags were already observable from register-400 / forgot-503
	// behavior, so this leaks nothing user-specific.
	mux.HandleFunc("GET /api/v1/site-config", b.handleSiteConfig)
	// Union user surface: routes are ALWAYS registered and gate per
	// request, so `union_enabled` truly hot-toggles both ways. (Previously
	// registration itself was gated on Enabled() at boot — a later off→on
	// toggle left the mux empty and the bind page showed "union disabled"
	// forever. Off still answers 404 on every route: zero surface.)
	requireUnion := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !b.union.Load().Enabled() {
				// Calls against a disabled module are a misconfiguration
				// signal worth seeing in the panel, not silence.
				b.webAccessLog(r, accesslog.Entry{Kind: accesslog.UnionIn,
					Outcome: accesslog.OutcomeDenied,
					Detail:  "module_disabled " + r.Method + " " + r.URL.Path})
				http.NotFound(w, r)
				return
			}
			sw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			h(sw, r)
			outcome := accesslog.OutcomeOK
			if sw.status >= 400 {
				outcome = accesslog.OutcomeFail
			}
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.UnionIn,
				Outcome: outcome,
				Detail:  r.Method + " " + r.URL.RequestURI() + " status=" + strconv.Itoa(sw.status)})
		}
	}
	mux.HandleFunc("GET /api/v1/union/servers", requireUnion(b.handleUnionServers))
	mux.HandleFunc("GET /api/v1/union/security-level", requireUnion(b.handleUnionSecurityLevel))
	mux.HandleFunc("GET /api/v1/union/detail", requireUnion(b.handleUnionDetail))
	mux.HandleFunc("GET /api/v1/union/unmapped", requireUnion(b.handleUnionUnmapped))
	mux.HandleFunc("POST /api/v1/union/bind", requireUnion(b.handleUnionBind))
	mux.HandleFunc("POST /api/v1/union/bindto", requireUnion(b.handleUnionBindTo))
	mux.HandleFunc("POST /api/v1/union/unbind", requireUnion(b.handleUnionUnbind))
	mux.HandleFunc("POST /api/v1/union/remapuuid", requireUnion(b.handleUnionRemapUUID))
	// Outer-most is the body cap, then the cookie origin gate, then the
	// verification gate: a pending account should read "verify first" rather
	// than tripping over a size limit on a request that was never going to be
	// served. Requests without a non-empty session cookie keep their existing
	// public and token-only behavior.
	return maxBody(cookieOriginGate(b.verifyWebGate(mux)))
}

// cookieOriginGate protects cookie-authenticated mutations. Safe methods and
// requests without a non-empty skin_session cookie pass through unchanged.
func cookieOriginGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" && !origingate.SameOrigin(r) {
			writeErrCode(w, http.StatusForbidden, "origin check failed", i18n.MsgOriginMismatch)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// maxBody caps request bodies at 1 MiB (review B P2: unbounded JSON fed
// argon2 over arbitrarily large inputs — cheap CPU/memory amplification).
// The texture upload is the one exemption: a skin PNG is not JSON, and holding
// the body to 1 MiB while the admin-configured file ceiling reaches 2 MiB only
// turned "your file is too large" into an unparseable-request error (and made
// the knob unturnable). Exempting it does not make it unbounded —
// handleUploadTexture applies its own bound (file ceiling + multipart frame
// slack), which is the larger but still finite limit.
func maxBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && !isUploadRoute(r) {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		next.ServeHTTP(w, r)
	})
}

// isUploadRoute matches the one multipart route mounted above (exact path: the
// registration in Handler has no wildcard segment).
func isUploadRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v1/me/textures"
}

// bodyTooLarge reports a read stopped by a MaxBytesReader cap. Callers use it
// to answer "the file is too big" instead of "I could not parse your request" —
// the truncation looks like a malformed body to the parser, but the player
// cannot act on that.
func bodyTooLarge(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

// statusRecorder captures the response status for the union inbound log.
// The JSON union handlers only use Header/WriteHeader/Write, so the plain
// wrapper (no Flusher/Hijacker passthrough) covers the surface.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErrCode is the only way this surface answers a failure: a stable
// machine-readable `code` that a language pack can translate, plus the `message`
// a client shows when it does not know the code. errorgate_test.go keeps both
// honest — no call site without a code, no code that is not in the catalogue.
// `error` carries the code too, so every non-2xx on this host — player-facing and
// admin alike — answers one envelope, as docs/launcher-api.md promises.
func writeDomain(w http.ResponseWriter, status int, err error, code string) {
	writeErrCode(w, status, err.Error(), code)
}

func writeErrCode(w http.ResponseWriter, status int, msg, code string) {
	writeJSON(w, status, map[string]string{
		"error": code, "message": msg, "code": code,
	})
}

// writeErrExtras is writeErrCode with machine-readable fields beside the code —
// the same channel `texture.duplicate_public` uses. It exists for the failures
// where the answer contains information the caller can only use as a number:
// a lockout without a remaining time is a message that says "later" and leaves
// the player hammering the button until the lock resets itself.
func writeErrExtras(w http.ResponseWriter, status int, msg, code string, extra map[string]any) {
	body := map[string]any{
		"error": code, "message": msg, "code": code,
	}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, status, body)
}

// writeLogged answers a failure the caller is not supposed to see and puts the
// reason in the log. Without this half, `message` would have to carry the Go
// error to keep the site debuggable — which is how credentials reach a client.
func writeLogged(r *http.Request, w http.ResponseWriter, status int, code, msg string, err error) {
	if err != nil {
		slog.Warn("webapi request failed", "method", r.Method, "path", r.URL.Path, "error", err, "code", code)
	}
	writeErrCode(w, status, msg, code)
}

func writeInternal(r *http.Request, w http.ResponseWriter, err error) {
	writeLogged(r, w, http.StatusInternalServerError, i18n.MsgInternal, "operation failed", err)
}

// writeErrBody answers a domain error plus the extra keys a client needs. The
// code is still mandatory; the extras are not an excuse to drop the envelope.
func writeErrBody(w http.ResponseWriter, status int, code string, err error, extra map[string]any) {
	body := map[string]any{
		"error": code, "message": err.Error(), "code": code,
	}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, status, body)
}

// writeDomain answers with a message that was written for the caller: a plugin
// guard's denial reason, a name-rule violation. Anything else carrying an error
// value is an internal failure and belongs in the log, not the body — the gate
// in errorgate_test.go draws that line.

// decodeJSON is a one-shot JSON body decoder.
func decodeJSON(r *http.Request, v interface{}) error {
	return json.NewDecoder(r.Body).Decode(v)
}

func (b *Backend) currentUser(r *http.Request) (int64, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return 0, store.ErrNotFound
	}
	return b.Store.SessionUser(r.Context(), c.Value)
}

func randomToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// ---- auth handlers ----

// handleSiteConfig: GET /api/v1/site-config — unauthenticated capability
// flags for the auth forms:
//   - invite_required: true → the register card shows a REQUIRED invite
//     field; false → the field is absent entirely (no dead "optional" box).
//   - mail_configured: smtpConfig != nil (same resolution as forgot: panel
//     option wins over env default). false → the register email field and
//     the whole forgot-password flow are unavailable in the UI.
//   - max_upload_kb: the size knob the upload check will actually apply, so the
//     form can state the real limit and refuse an oversized file before it
//     costs the player an upload.
//
// handlePluginUI exposes enabled plugin pages/slots/i18n plus the host's
// additive capability list. It is public and contains no secrets; pages are
// filtered by area/permission client-side and the backend still enforces
// route tiers.
func (b *Backend) handlePluginUI(w http.ResponseWriter, r *http.Request) {
	list := []plugin.UI{}
	if b.PluginUI != nil {
		list = b.PluginUI()
	}
	resp := map[string]interface{}{"plugins": list}
	if b.PluginHostInfo != nil {
		info := b.PluginHostInfo()
		resp["capabilities"] = info.Capabilities
		resp["slots"] = info.Slots
		resp["hostVersion"] = info.Version
	}
	writeJSON(w, http.StatusOK, resp)
}

func (b *Backend) handleSiteConfig(w http.ResponseWriter, r *http.Request) {
	year := time.Now().Year()
	footer := appearance.Footer{
		Links:    []appearance.FooterLink{},
		SiteName: b.SiteName,
		Year:     year,
	}
	if b.Appearance != nil {
		footer = b.Appearance.FooterData(r.Context(), b.SiteName, b.BaseURL, year)
	}
	// Maintenance flags: the SPA shows administrators a notice with a link to
	// the maintenance settings and tells a visitor who just signed in why the
	// rest of the site answers 503.
	optVal := func(key string) string {
		v, ok, err := b.Store.GetOption(r.Context(), key)
		if err != nil || !ok {
			return ""
		}
		return v
	}
	writeJSON(w, http.StatusOK, func() map[string]interface{} {
		resp := map[string]interface{}{
			"site_name":       b.SiteName,
			"invite_required": b.inviteRequired(r.Context()),
			"mail_configured": b.smtpConfig(r.Context()) != nil,
			"union_enabled":   b.union.Load().Enabled(),
			"max_upload_kb":   b.Store.MaxUploadKB(r.Context(), texture.MaxUploadBytes>>10),
			// The help page states the email-verification step only when the gate is
			// actually on; without this it would either guess or stay silent on the
			// one reason a player gets refused at the door.
			"verify_gate_enabled":  b.Ygg != nil && b.Ygg.VerificationRequired(r.Context()),
			"oidc_enabled":         b.OIDCEnabled,
			"serveraccess_enabled": b.ServerAccessEnabled != nil && b.ServerAccessEnabled(),
			"external_providers":   b.externalProviders(),
			"passkey_enabled":      func() bool { _, ok := b.passkeyRP(r.Context()); return ok }(),
			"maintenance": map[string]bool{
				"enabled":         maint.Truthy(optVal("maintenance_enabled")),
				"block_protocols": maint.Truthy(optVal("maintenance_block_protocols")),
			},
			"footer": footer,
		}
		// Absent while the switch is off, so an off site neither shows the entry
		// nor tells anyone which pictures it has prepared.
		if b.Appearance != nil {
			if gp := b.Appearance.GroupPhoto(r.Context()); gp != nil {
				resp["group_photo"] = gp
			}
			// The topbar logo of the active pack; absent means the built-in mark.
			if logo := b.Appearance.BrandLogo(r.Context()); logo != "" {
				resp["brand_logo"] = logo
			}
		}
		// Captcha is exposed only while it is enabled: the frontend must not
		// load a provider script for a half-filled or switched-off config.
		if c := b.publicCaptcha(r.Context()); c != nil {
			resp["captcha"] = c
		}
		return resp
	}())
}

func (b *Backend) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Nickname string `json:"nickname"`
		Password string `json:"password"`
		// invitationCode is the legacy field name (blessing plugin register form).
		InvitationCode string `json:"invitationCode"`
		// PluginData carries host-rendered plugin fields keyed by plugin name.
		PluginData map[string]json.RawMessage `json:"pluginData"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if !b.checkCaptcha(w, r) {
		return
	}
	if b.Limiter != nil && !b.Limiter.Allow("ip:"+ygg.ClientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
		return
	}
	req.Nickname = strings.TrimSpace(req.Nickname)
	if !nickRe.MatchString(req.Nickname) {
		writeErrCode(w, http.StatusBadRequest, "nickname must be 2-24 letters, digits, underscores or Chinese characters", i18n.MsgNicknameInvalid)
		return
	}
	// The verification gate is enforced at the server door (ygg.Service.
	// verificationBlocks), but an account with no address can never satisfy it:
	// there is nothing to mail. Requiring the address here is what makes the
	// switch honest — otherwise a player registers, browses the whole site, and
	// only discovers the wall when joining. Runs with the other input rules,
	// before any hashing, invitation consumption or row is written.
	if req.Email == "" && b.verificationEnabled(r.Context()) {
		writeErrCode(w, http.StatusBadRequest, "email address is required while this site verifies emails before joining", i18n.MsgEmailRequired)
		return
	}
	if req.Email != "" && !mailRe.MatchString(req.Email) {
		writeErrCode(w, http.StatusBadRequest, "email address is not valid", i18n.MsgEmailInvalid)
		return
	}
	if len(req.Password) < 8 {
		writeErrCode(w, http.StatusBadRequest, "password must be at least 8 characters", i18n.MsgPasswordTooShort)
		return
	}
	// Per-IP registration cap (blessing AuthController: count >= regs_per_ip
	// rejects; default 3, 0 = off). Checked before any hashing work.
	if limit := b.Store.RegsPerIP(r.Context()); limit > 0 {
		if n, err := b.Store.CountUsersByIP(r.Context(), ygg.ClientIP(r)); err == nil && n >= limit {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
				Outcome: accesslog.OutcomeDenied, Who: req.Nickname, Detail: "ip_cap"})
			writeErrCode(w, http.StatusForbidden, "this IP reached the registration limit", i18n.MsgIPLimit)
			return
		}
	}
	pluginData, perr := b.pluginFormData("auth.register", req.PluginData)
	if perr != nil {
		writePluginFormError(w, perr)
		return
	}
	guardData := map[string]any{"email": req.Email, "nickname": req.Nickname}
	if len(pluginData) > 0 {
		guardData["pluginData"] = pluginData
	}
	if err := b.checkGuard(r.Context(), "user.registration.check", plugin.EventPayload{
		IP: ygg.ClientIP(r), Data: guardData,
	}); err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
			Outcome: accesslog.OutcomeDenied, Who: req.Nickname, Detail: "plugin_guard"})
		writeDomain(w, http.StatusForbidden, err, i18n.MsgGuardDenied)
		return
	}
	hash, err := auth.HashArgon2id(req.Password)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	code := strings.TrimSpace(req.InvitationCode)
	if code == "" && b.inviteRequired(r.Context()) {
		writeErrCode(w, http.StatusBadRequest, "invitation code is required", i18n.MsgInviteRequired)
		return
	}
	var uid int64
	if code != "" {
		uid, err = b.Store.CreateUserWithInvitation(r.Context(), req.Email, req.Nickname, hash, b.MaxChars, code, ygg.ClientIP(r))
		if errors.Is(err, store.ErrNotFound) {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
				Outcome: accesslog.OutcomeFail, Who: req.Nickname, Detail: "bad_invite"})
			writeErrCode(w, http.StatusBadRequest, "invitation code is not valid", i18n.MsgInviteInvalid)
			return
		}
	} else {
		uid, err = b.Store.CreateUser(r.Context(), req.Email, req.Nickname, hash, b.MaxChars, ygg.ClientIP(r))
	}
	if err != nil {
		if !errors.Is(err, store.ErrDuplicate) {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
				Outcome: accesslog.OutcomeFail, Who: req.Nickname, Detail: "create_failed"})
			writeInternal(r, w, err)
			return
		}
		// Which of the two columns fired is not in the error, so ask — on the
		// failure path only. Naming the taken half is the difference between a
		// player changing one field and trying both for ten minutes.
		if req.Email != "" {
			if _, eerr := b.Store.UserByEmail(r.Context(), req.Email); eerr == nil {
				b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
					Outcome: accesslog.OutcomeFail, Who: req.Nickname, Detail: "email_taken"})
				writeErrCode(w, http.StatusConflict, "email already taken", i18n.MsgEmailTaken)
				return
			}
		}
		if taken, nerr := b.Store.NicknameTaken(r.Context(), req.Nickname); nerr == nil && taken {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
				Outcome: accesslog.OutcomeFail, Who: req.Nickname, Detail: "nickname_taken"})
			writeErrCode(w, http.StatusConflict, "nickname already taken", i18n.MsgNicknameTaken)
			return
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
			Outcome: accesslog.OutcomeFail, Who: req.Nickname, Detail: "taken"})
		writeErrCode(w, http.StatusConflict, "nickname or email already taken", i18n.MsgIdentifierTaken)
		return
	}
	if err := b.issueSession(w, r, uid); err != nil {
		writeLogged(r, w, http.StatusInternalServerError, i18n.MsgSessionFailed, "session could not be created, try again", err)
		return
	}
	b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebRegister,
		Outcome: accesslog.OutcomeOK, UID: uid, Who: req.Nickname,
		Detail: "invite=" + strconv.FormatBool(code != "")})
	if b.OnUserLifecycle != nil {
		b.OnUserLifecycle(r.Context(), plugin.UserLifecycleEvent{Kind: "registered", UserID: uid})
	}
	evData := map[string]any{}
	if len(pluginData) > 0 {
		evData["pluginData"] = pluginData
	}
	b.emitEvent(r.Context(), "user.registered", plugin.EventPayload{
		UserID: uid, PlayerName: req.Nickname, IP: ygg.ClientIP(r),
		Data: evData,
	})
	// Sites that enforce the gate would otherwise hand out an account that
	// cannot join: send the verification link now. Best-effort — registration
	// succeeded and the profile page can resend.
	if req.Email != "" && b.verificationEnabled(r.Context()) {
		b.sendVerificationMailDetached(uid, req.Email, webi18n.ResolveLang(r))
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id": uid, "nickname": req.Nickname, "permission": 0,
		// Same field as login: with a zero grace window the account is
		// pending from the first second, and the shell has to know that
		// before it draws anything else.
		"verifyRequired": b.VerifyPending(r.Context(), uid),
	})
}

func (b *Backend) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Identifier string `json:"identifier"` // email or nickname
		Password   string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	// Bot check before the password limiter: a failed or unavailable captcha
	// must not consume a rate-limit slot or a login-failure count.
	if !b.checkCaptcha(w, r) {
		return
	}
	idKey := "id:" + strings.ToLower(strings.TrimSpace(req.Identifier))
	ipKey := "ip:" + ygg.ClientIP(r)
	// The limiter keys on whatever the visitor typed, because it has to tell two
	// accounts apart whether they signed in by address or by nickname. The log
	// field does not get that latitude: a table retained for 90 days would
	// otherwise keep a permanent copy of every address that failed to log in, so
	// every Entry below writes the masked form.
	if b.Limiter != nil {
		if b.Limiter.Locked(idKey) {
			ra := int(b.Limiter.RetryAfter(idKey).Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(ra))
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
				Outcome: accesslog.OutcomeDenied, Who: redact.Identifier(req.Identifier), Detail: "locked"})
			// The header is for HTTP clients; the body field is for the SPA,
			// which never sees response headers (fetch/XHR wrappers hand the
			// page a parsed body and a status).
			writeErrExtras(w, http.StatusTooManyRequests, "too many attempts, try again later",
				i18n.MsgRateLimited, map[string]any{"retry_after_seconds": ra})
			return
		}
		if !b.Limiter.Allow(ipKey) {
			b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
				Outcome: accesslog.OutcomeDenied, Who: redact.Identifier(req.Identifier), Detail: "rate_limited"})
			// No seconds here: the sliding-window counter (Limiter.Allow) does
			// not record a lockout time the way the failure box does, so
			// RetryAfter would only ever answer 0. "slow down" is the honest
			// message for a per-minute burst.
			writeErrCode(w, http.StatusTooManyRequests, "too many requests, please slow down", i18n.MsgRateLimited)
			return
		}
	}
	u, err := b.Store.UserByIdentifier(r.Context(), req.Identifier)
	if err != nil {
		if b.Limiter != nil {
			b.Limiter.Fail(idKey)
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeFail, Who: redact.Identifier(req.Identifier), Detail: "unknown_account"})
		writeErrCode(w, http.StatusUnauthorized, "wrong account or password", i18n.MsgCredentials)
		return
	}
	// Verify errors (DB/schema problems) must NOT masquerade as a wrong
	// password (review P2: at cutover a schema gap would present as
	// "everyone's password is wrong"). Only a clean !ok is 401.
	ok, err := b.Store.VerifyPassword(r.Context(), u.ID, req.Password)
	if err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeError, UID: u.ID, Who: redact.Identifier(req.Identifier), Detail: "verify_error"})
		writeInternal(r, w, err)
		return
	}
	if !ok {
		if b.Limiter != nil {
			b.Limiter.Fail(idKey)
		}
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeFail, UID: u.ID, Who: redact.Identifier(req.Identifier), Detail: "bad_password"})
		writeErrCode(w, http.StatusUnauthorized, "wrong account or password", i18n.MsgCredentials)
		return
	}
	// Lazy rehash: legacy digest verified -> upgrade in place (official
	// strategy: login success triggers changePassword).
	if algo, err := b.Store.UserPasswordAlgo(r.Context(), u.ID); err == nil && strings.HasPrefix(algo, "legacy") {
		if nh, err := auth.HashArgon2id(req.Password); err == nil {
			_ = b.Store.RehashPassword(r.Context(), u.ID, nh)
		}
	}
	// Second step: an account with confirmed TOTP gets no session on the
	// password alone. The challenge is a short-lived hashed row; the raw token
	// lives only in the scoped HttpOnly cookie set here.
	enabled, err := b.Store.TOTPEnabled(r.Context(), u.ID)
	if err != nil {
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeError, UID: u.ID, Who: redact.Identifier(req.Identifier), Detail: "totp_state"})
		writeInternal(r, w, err)
		return
	}
	if enabled {
		tok := randomToken()
		exp := time.Now().Add(twoFactorChallengeTTL)
		if err := b.Store.CreateLoginChallenge(r.Context(), sha256Hex(tok), u.ID, twoFactorChallengePurp, exp); err != nil {
			writeInternal(r, w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: twoFactorCookie, Value: tok, Path: twoFactorCookiePath, MaxAge: int(twoFactorChallengeTTL.Seconds()),
			HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isSecureRequest(r),
		})
		b.webAccessLog(r, accesslog.Entry{Kind: accesslog.WebLogin,
			Outcome: accesslog.OutcomeOK, UID: u.ID, Who: u.Nickname, Detail: "password_ok_2fa"})
		writeJSON(w, http.StatusOK, map[string]interface{}{"two_factor_required": true})
		return
	}
	if b.Limiter != nil {
		b.Limiter.Succeed(idKey)
	}
	b.finishLogin(w, r, u.ID, "web", req.Identifier)
}

// issueSession persists and hands out a session cookie. The store write is
// no longer swallowed (review P2: a failed INSERT left the client holding a
// cookie for a nonexistent session — silent 401 loop); Secure follows the
// request scheme (TLS or trusted-proxy X-Forwarded-Proto).
func (b *Backend) issueSession(w http.ResponseWriter, r *http.Request, uid int64) error {
	tok := randomToken()
	exp := time.Now().Add(30 * 24 * time.Hour)
	if err := b.Store.CreateSessionMeta(context.Background(), tok, uid, exp, ygg.ClientIP(r), r.UserAgent()); err != nil {
		return err
	}
	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Expires: exp, Secure: secure,
	})
	return nil
}

func (b *Backend) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = b.Store.DeleteSession(r.Context(), c.Value)
	}
	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secure,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (b *Backend) handleMe(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	u, err := b.Store.UserByID(r.Context(), uid)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	limit := b.MaxChars
	if n, err := b.Store.UserPlayerLimit(r.Context(), uid); err == nil && n > 0 {
		limit = n
	}
	// blessing parity: raw legacy permission (0 normal, >0 admin, -1 banned)
	// — the frontend gates the admin panel entry on it. Additive field.
	perm := 0
	if p, err := b.Store.UserPermission(r.Context(), uid); err == nil {
		perm = p
	}
	// User-center dashboard extras (A 级批次): player count vs limit for the
	// usage card, storage bytes for "存储 1/1MB"-style display, avatar hash
	// for the profile page. Storage = sum of own texture file sizes (small
	// N per user; missing file = skipped, not fatal).
	playerCount := 0
	if ps, err := b.Store.PlayersByUID(r.Context(), uid); err == nil {
		playerCount = len(ps)
	}
	storageBytes := int64(0)
	if texs, err := b.Store.ListTextures(r.Context(), uid); err == nil {
		for _, tx := range texs {
			if p, err := b.Textures.Path(tx.Hash); err == nil {
				if fi, err := statFile(p); err == nil {
					storageBytes += fi
				}
			}
		}
	}
	avatarHash := ""
	if h, err := b.Store.UserAvatarHash(r.Context(), uid); err == nil {
		avatarHash = h
	}
	// One read answers both questions the shell asks: whether this account is
	// blocked, and which mailbox the block is waiting on. Asking for the
	// address separately would be a second read of a row the gate just read —
	// and it would happen on every site, gate or no gate.
	gatePending, gateRow := b.gateVerdict(r.Context(), uid)
	gateEmail := ""
	if gatePending {
		// Sent only while the block is real: an ordinary deployment keeps the
		// /me body it has always had.
		gateEmail = gateRow.Email
	}
	// Two-factor state rides along so the profile page and the 2FA login card
	// do not need a second round trip.
	totpEnabled := false
	if en, err := b.Store.TOTPEnabled(r.Context(), uid); err == nil {
		totpEnabled = en
	}
	backupLeft := 0
	if totpEnabled {
		if n, err := b.Store.CountBackupCodesLeft(r.Context(), uid); err == nil {
			backupLeft = n
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id": u.ID, "nickname": u.Nickname,
		"email":         gateEmail,
		"emailVerified": u.EmailVerified, "playerLimit": limit,
		"permission": perm,
		// The shell needs the gate's *verdict*, not just the flag: a verified
		// row inside a grace window is usable, an unverified row past it is
		// not, and the two answers render different screens. Free when the
		// gate is off, so the panel can never show a feature the same request
		// would then refuse.
		"verifyRequired": gatePending,
		"playerCount":    playerCount, "storageBytes": storageBytes,
		"avatarHash": avatarHash,
		// Inbox badge rides along so the shell does not need a second round trip.
		"unreadNotifications": b.unreadNotifications(r.Context(), uid),
		"totp_enabled":        totpEnabled,
		"backup_codes_left":   backupLeft,
	})
}

// ---- textures ----

func (b *Backend) handleListTextures(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	limit, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	typ := strings.TrimSpace(r.URL.Query().Get("type"))
	if typ != "" && typ != "skin" && typ != "cape" {
		writeErrCode(w, http.StatusBadRequest, "texture type filter must be skin or cape", i18n.MsgTextureBadType)
		return
	}
	rows, total, err := b.Store.ListTexturesPage(r.Context(), uid, q, typ, limit, offset)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	type item struct {
		ID          int64  `json:"id"`
		Type        string `json:"type"`
		Hash        string `json:"hash"`
		Model       string `json:"model"`
		Description string `json:"description"`
		Detail      string `json:"detail,omitempty"`
		Source      string `json:"source,omitempty"`
		SourceURL   string `json:"sourceUrl,omitempty"`
		URL         string `json:"url"`
		PreviewURL  string `json:"previewURL"`
		InCloset    bool   `json:"inCloset"`
		UploadAt    string `json:"uploadAt"`
	}
	out := make([]item, 0, len(rows))
	for _, t := range rows {
		preview := ""
		if t.Type == "skin" {
			preview = previewThumbURL(t.ID)
		}
		out = append(out, item{
			ID: t.ID, Type: t.Type, Hash: t.Hash, Model: t.Model,
			Description: t.Description, Detail: t.DetailMD,
			Source: t.Source, SourceURL: t.SourceURL,
			URL:        b.textureURL(r.Context(), t.Hash, t.Type),
			PreviewURL: preview,
			InCloset:   t.InCloset,
			UploadAt:   t.UploadAt.Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"textures": out, "total": total})
}

// uploadBodySlack is the room left in the multipart body for the framing that
// is not file bytes: the boundary, the field names, the filename, and the
// metadata fields the upload form carries.
const uploadBodySlack = 1 << 20

func (b *Backend) handleUploadTexture(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	// maxBody lets this route through (a PNG is not argon2 bait), so the bound
	// lives here instead: file ceiling + frame slack. Any larger, and the body
	// stops being read rather than filling a temp file.
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, texture.MaxUploadBytes+uploadBodySlack)
	}
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		if bodyTooLarge(err) {
			// Same sentence the file-size check in the account service gives: the
			// player's action is the same (pick a smaller file), and "I could not
			// parse your request" is not something anyone can act on.
			writeErrCode(w, http.StatusRequestEntityTooLarge, "upload body exceeds the site limit", account.CodeTooLarge)
			return
		}
		writeErrCode(w, http.StatusBadRequest, "multipart parse failed", i18n.MsgBadBody)
		return
	}
	typ := texture.Type(r.FormValue("type"))
	if typ != texture.TypeSkin && typ != texture.TypeCape {
		writeErrCode(w, http.StatusBadRequest, "type must be skin|cape", i18n.MsgInvalidValue)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "file required", i18n.MsgMissingField)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, texture.MaxUploadBytes+1))
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "read upload failed", i18n.MsgBadBody)
		return
	}
	detail := strings.TrimSpace(r.FormValue("detail"))
	source := strings.ToLower(strings.TrimSpace(r.FormValue("source")))
	sourceURL := strings.TrimSpace(r.FormValue("sourceUrl"))
	public := r.FormValue("public") != "false"
	pluginData, perr := b.pluginFormDataJSON("texture.upload", r.FormValue("pluginData"))
	if perr != nil {
		writePluginFormError(w, perr)
		return
	}
	v, created, aerr := b.Account.UploadTextureMeta(r.Context(), uid, string(typ), r.FormValue("model"), account.UploadMeta{
		Name: strings.TrimSpace(r.FormValue("description")), DetailMD: detail,
		Source: source, SourceURL: sourceURL, Public: public,
	}, data, account.CallMeta{
		IP: ygg.ClientIP(r), Filename: hdr.Filename, PluginData: pluginData,
	})
	if aerr != nil {
		writeAccountErr(w, aerr)
		return
	}
	if public {
		b.indexNowPush(v.ID)
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]interface{}{
		"id": v.ID, "type": v.Type, "hash": v.Hash,
		"url": b.textureURL(r.Context(), v.Hash, v.Type), "created": created,
		"description": v.Description, "detail": v.DetailMD,
		"source": v.Source, "sourceUrl": v.SourceURL, "public": public,
	})
}

// ---- players ----

// pageParams reads ?page=&pageSize= for the user's own lists. Page 1 is the
// default and the size is capped: these lists used to render every row of a
// 700-texture account at once.
func pageParams(r *http.Request) (limit, offset int) {
	const maxPage = 200
	limit = 50
	if v, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil && v > 0 {
		limit = v
	}
	if limit > maxPage {
		limit = maxPage
	}
	page := 1
	if v, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && v > 0 {
		page = v
	}
	return limit, dbx.Offset(page, limit)
}

// textureURL resolves a texture URL and lets plugin URL filters rewrite it
// (fail-open: a plugin error keeps the host-built URL).
func (b *Backend) textureURL(ctx context.Context, hash, typ string) string {
	u := b.Store.TextureURL(hash)
	if b.TextureURL != nil {
		u = b.TextureURL(ctx, hash, u, typ)
	}
	return u
}

// playerView is the web-facing projection of one player. The launcher protocol
// (ygg.Player) deliberately keeps the raw texture hashes out of JSON — they are
// pre-rewrite content addresses, useful to plugin URL filters but not to a
// launcher. The web page needs exactly that value: to say "this player is
// already wearing this texture" it must compare content addresses, not the
// rewritten URL, which any filter may have reshaped. The embedded type keeps
// every existing key name, so this is additive for clients.
type playerView struct {
	ygg.Player
	SkinTID  int64  `json:"SkinTID"`
	CapeTID  int64  `json:"CapeTID"`
	SkinHash string `json:"SkinHash"`
	CapeHash string `json:"CapeHash"`
	// The server-rendered thumbnail of the mounted skin (left half back, right
	// half front), empty when nothing is mounted. Lists draw it instead of
	// opening one WebGL context per character.
	SkinPreviewURL string `json:"SkinPreviewURL"`
}

func (b *Backend) handleListPlayers(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	rows, aerr := b.Account.ListPlayers(r.Context(), uid)
	if aerr != nil {
		writeAccountErr(w, aerr)
		return
	}
	players := make([]ygg.Player, 0, len(rows))
	for _, p := range rows {
		lp := ygg.Player{
			ID: p.ID, UID: p.UID, Name: p.Name, UUID: p.UUID,
			SkinModel: p.SkinModel, SkinHash: p.SkinHash, CapeHash: p.CapeHash,
		}
		if p.SkinHash != "" {
			lp.SkinURL = b.Store.TextureURL(p.SkinHash)
		}
		if p.CapeHash != "" {
			lp.CapeURL = b.Store.TextureURL(p.CapeHash)
		}
		players = append(players, lp)
	}
	ctx := r.Context()
	for i := range players {
		p := &players[i]
		if b.TextureURL != nil {
			if p.SkinURL != "" {
				p.SkinURL = b.TextureURL(ctx, p.SkinHash, p.SkinURL, "skin")
			}
			if p.CapeURL != "" {
				p.CapeURL = b.TextureURL(ctx, p.CapeHash, p.CapeURL, "cape")
			}
		}
		if b.ProfileFilter != nil {
			pf := plugin.UserProfileFilter{
				PlayerID: p.ID, PlayerName: p.Name, UUID: p.UUID,
				TexturesURL: map[string]string{"SKIN": p.SkinURL, "CAPE": p.CapeURL},
			}
			b.ProfileFilter(ctx, &pf)
			p.SkinURL = pf.TexturesURL["SKIN"]
			p.CapeURL = pf.TexturesURL["CAPE"]
		}
	}
	// `rows` and `players` are built in the same order, one entry per player, so
	// the projection can pair the launcher-shaped view with the store-side ids.
	views := make([]playerView, 0, len(players))
	for i := range players {
		preview := ""
		if rows[i].SkinTID != 0 && rows[i].SkinHash != "" {
			preview = previewThumbURL(rows[i].SkinTID)
		}
		views = append(views, playerView{
			Player:   players[i],
			SkinTID:  rows[i].SkinTID,
			CapeTID:  rows[i].CapeTID,
			SkinHash: rows[i].SkinHash,
			CapeHash: rows[i].CapeHash,

			SkinPreviewURL: preview,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"players": views})
}

func (b *Backend) handleCreatePlayer(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	v, created, aerr := b.Account.CreatePlayer(r.Context(), uid, req.Name, account.CallMeta{IP: ygg.ClientIP(r)})
	if aerr != nil {
		writeAccountErr(w, aerr)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]interface{}{"id": v.ID, "name": v.Name, "uuid": v.UUID})
}

// handleSetSkin / handleSetCape point a player at one of the user's textures.
func (b *Backend) handleSetSkin(w http.ResponseWriter, r *http.Request) {
	b.setPlayerTexture(w, r, "skin")
}
func (b *Backend) handleSetCape(w http.ResponseWriter, r *http.Request) {
	b.setPlayerTexture(w, r, "cape")
}

func (b *Backend) setPlayerTexture(w http.ResponseWriter, r *http.Request, kind string) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	pid, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var req struct {
		TextureID int64 `json:"textureId"` // 0 = unset
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if _, aerr := b.Account.SetTexture(r.Context(), uid, pid, kind, req.TextureID, account.CallMeta{IP: ygg.ClientIP(r)}); aerr != nil {
		writeAccountErr(w, aerr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "playerId": pid})
}

// handleAnnouncement: public site announcement. Markdown source (raw) plus
// server-sanitized HTML (goldmark + bluemonday — 拍板双层消毒的服务端层；
// the frontend re-sanitizes with marked + DOMPurify before v-html). Empty
// raw hides the card client-side.
func (b *Backend) handleAnnouncement(w http.ResponseWriter, r *http.Request) {
	raw := b.Store.Announcement(r.Context())
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"announcement": raw,
		"html":         announce.Render(raw),
	})
}

var _ = errors.Is
