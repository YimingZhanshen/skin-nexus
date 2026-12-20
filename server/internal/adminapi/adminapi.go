// Package adminapi serves the operator surface: user list, texture list,
// weak-hash dashboard, signing key fingerprint, audit log.
//
// Admin gating (blessing parity, 2026-10-24): EITHER a web session whose
// account carries the legacy admin permission (users.permission > 0) — the
// admin logs in normally and the panel works without ceremony — OR the
// shared admin token (X-Admin-Token header, SKIN_ADMIN_TOKEN env) as the
// machine/API fallback only when no non-empty web session cookie is present
// (empty env = token path locked).
package adminapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/indexnow"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/origingate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

type Backend struct {
	Store    *store.Mysql
	Ygg      *ygg.Service
	AdminTok string
	// VerifyGate is the webapi gate's own verdict, handed over as a value by
	// main. This package deliberately does not read the two options itself: a
	// second implementation of "is this account pending?" is how the panel
	// ends up answering a different question than the user centre did.
	// nil = the panel does not ask (today's behaviour, byte for byte).
	VerifyGate func(ctx context.Context, uid int64) bool
	// Account is the shared business layer (same service the user-facing API
	// uses) — texture deletion needs its guards, events and file access.
	Account        *account.Service
	union          UnionDeps       // nil until MountUnion (module disabled = no routes)
	sharedClientID string          // guard: shared launcher client cannot be deleted
	appearance     *AppearanceDeps // nil until MountAppearance
	plugins        *PluginsDeps    // nil until MountPlugins (no plugin routes)
	// Jobs is the durable plugin job queue (nil = jobs API disabled).
	Jobs *jobs.Store
	// IndexNow is the shared dispatcher the web API's event path already uses.
	// The settings panel's manual push and ledger views read it through this
	// field (nil = feature unused); both backends share the same submit ledger.
	IndexNow *indexnow.Dispatcher
	// indexnowPushMu single-flights manual pushes: a second click while the
	// first run is still talking to the engine answers 409 instead of queueing.
	indexnowPushMu sync.Mutex
	// SettingsDefaults carries env-derived fallbacks for the settings panel
	// (injected by main from config).
	SettingsDefaults map[string]string
	// ThemePalette / ThemeID bake the active theme into the panel test letter
	// (nil = default palette / no theme); main wires closures, same as webapi.
	ThemePalette func() map[string]string
	ThemeID      func() string
	// OnUserCredentialChange fires on admin password reset (main wires OIDC
	// grant revocation — same semantics as the self-service change).
	OnUserCredentialChange func(uid int64)
	// OnUserDeleted fires after a successful user deletion with the (uuid,
	// name) pairs of the account's players, read BEFORE the transactional
	// delete (players/uuid_map rows are gone afterwards). main wires the
	// best-effort union hub announcement (webapi create-sync precedent).
	OnUserDeleted func(uid int64, players [][2]string)
	// OnUserLifecycle mirrors admin-driven deletions into the plugin host's
	// lifecycle event stream (nil = no plugins).
	OnUserLifecycle func(ctx context.Context, e plugin.UserLifecycleEvent)
	// OnPlayerDeleted fires after an admin player deletion with the
	// (uuid, name) captured before the delete — main wires the same
	// best-effort union hub announcement as OnUserDeleted (B3).
	OnPlayerDeleted OnPlayerDeletedHook
	// OnPlayerRenamed fires after a successful admin rename with the uuid that
	// did not move and the new name. This path writes through the store rather
	// than account.Service, so it needs its own hook for the hub announcement
	// the reference makes on PlayerProfileUpdated (bootstrap.php:97-108).
	OnPlayerRenamed func(uuid, name string)
	// OnSettingChanged fires after a successful settings PUT with the key
	// and stored value — main wires the union hot-apply (union_enabled /
	// union_api_root / union_member_key take effect without a restart,
	// 2026-10-24 拍板「热切换」).
	OnSettingChanged func(key, value string)
	// Build/runtime facts injected by main for the status page.
	Version       string
	BuildCommit   string
	BuildTime     string
	BuildBranch   string
	Environment   string
	BaseURL       string
	Listen        string
	DataDir       string
	MigrationsDir string
	SiteName      string
	StartedAt     time.Time
	OIDCEnabled   bool
	// StorageBytes sums the texture files on disk (main injects a walk of
	// the textures dir — the textures table has no size column and the
	// schema is frozen; nil = storage card shows "—").
	StorageBytes func() (int64, error)
	// Diagnostics feeds the deployment self-check (GET /diagnostics): the
	// paths and probes only the boot knows. Zero values report `skip`.
	Diagnostics DiagnosticsDeps
}

func New(st *store.Mysql, yggSvc *ygg.Service) *Backend {
	return &Backend{Store: st, Ygg: yggSvc, AdminTok: os.Getenv("SKIN_ADMIN_TOKEN")}
}

// jsonDecode is a one-shot JSON body decoder shared by admin handlers.
func jsonDecode(r *http.Request, v interface{}) error {
	return json.NewDecoder(r.Body).Decode(v)
}

func (b *Backend) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/admin/v1/overview", b.auth(b.handleOverview))
	mux.HandleFunc("GET /api/admin/v1/status", b.auth(b.handleStatus))
	// Deployment self-check (U16): mutable configuration + filesystem + a real
	// preview render, so it is a separate handler from the /status snapshot.
	mux.HandleFunc("GET /api/admin/v1/diagnostics", b.auth(b.handleDiagnostics))
	// Diagnostics archive + live log viewer (M2.2).
	mux.HandleFunc("GET /api/admin/v1/diagnostics/logs", b.auth(b.handleDiagnosticsLogs))
	mux.HandleFunc("GET /api/admin/v1/diagnostics/export", b.auth(b.handleDiagnosticsExport))
	// Test send (U17): web session only, recipient always the caller's own
	// address — there is no `to` field to turn this into a relay.
	mux.HandleFunc("POST /api/admin/v1/mail-test", b.auth(b.handleMailTest))
	// Captcha self-test (M4): verifies a token from the settings panel's
	// widget with the saved keys — the same check the player doors run.
	mux.HandleFunc("POST /api/admin/v1/captcha/test", b.auth(b.handleCaptchaTest))
	// IndexNow manual push (settings panel): seeds the existing public library
	// when the feature is switched on. Web session only — it has an outward
	// side effect and needs a human actor for the audit row.
	mux.HandleFunc("POST /api/admin/v1/indexnow/push", b.auth(b.handleIndexNowPush))
	// IndexNow submit ledger (M7): counts + recent rows for the settings panel,
	// and requeueing of failed rows (outward side effect → web session only).
	mux.HandleFunc("GET /api/admin/v1/indexnow/submissions", b.auth(b.handleIndexNowSubmissions))
	mux.HandleFunc("POST /api/admin/v1/indexnow/retry-failed", b.auth(b.handleIndexNowRetryFailed))
	mux.HandleFunc("GET /api/admin/v1/users", b.auth(b.handleUsers))
	mux.HandleFunc("GET /api/admin/v1/textures", b.auth(b.handleTextures))
	mux.HandleFunc("GET /api/admin/v1/audit", b.auth(b.handleAudit))
	mux.HandleFunc("GET /api/admin/v1/reports", b.auth(b.handleReportsList))
	mux.HandleFunc("POST /api/admin/v1/reports/{id}/resolve", b.auth(b.handleReportResolve))
	mux.HandleFunc("PUT /api/admin/v1/textures/{tid}/moderation", b.auth(b.handleTextureModeration))
	mux.HandleFunc("POST /api/admin/v1/textures/{tid}/strike", b.auth(b.handleTextureStrike))
	mux.HandleFunc("DELETE /api/admin/v1/textures/{tid}", b.auth(b.handleTextureDelete))
	// Access/communication logs (2026-10-26 运维观测面): web + launcher
	// logins, ygg server traffic, union traffic — filterable/paged.
	mux.HandleFunc("GET /api/admin/v1/access-logs", b.auth(b.handleAccessLogs))
	// Access-log diagnostic mode switch (2026-11-05 拍板, slice 5b): the read is
	// open to every admin; the writes are super-admin (permission=2) web-session
	// only and are guarded inside the handler, not by the b.auth wrapper.
	mux.HandleFunc("GET /api/admin/v1/access-log/detail-mode", b.auth(b.handleDetailModeGet))
	mux.HandleFunc("GET /api/admin/v1/access-log/details", b.auth(b.handleAccessLogDetails))
	mux.HandleFunc("POST /api/admin/v1/access-log/detail-mode", b.auth(b.handleDetailModeSet))
	mux.HandleFunc("DELETE /api/admin/v1/access-log/detail-mode", b.auth(b.handleDetailModeDelete))
	// Invitation codes (1:1 live blessing plugin admin surface).
	mux.HandleFunc("GET /api/admin/v1/invitation-codes", b.auth(b.handleInvitationList))
	mux.HandleFunc("POST /api/admin/v1/invitation-codes", b.auth(b.handleInvitationGenerate))
	mux.HandleFunc("PUT /api/admin/v1/invitation-codes", b.auth(b.handleInvitationEdit))
	mux.HandleFunc("GET /api/admin/v1/settings", b.auth(b.handleSettingsGet))
	mux.HandleFunc("PUT /api/admin/v1/settings", b.auth(b.handleSettingsPut))
	mux.HandleFunc("POST /api/admin/v1/users/{id}/password", b.auth(b.handleUserSetPassword))
	mux.HandleFunc("PUT /api/admin/v1/users/{id}/email", b.auth(b.handleUserSetEmail))
	mux.HandleFunc("PUT /api/admin/v1/users/{id}/nickname", b.auth(b.handleUserSetNickname))
	mux.HandleFunc("PUT /api/admin/v1/users/{id}/verification", b.auth(b.handleUserSetVerification))
	mux.HandleFunc("PUT /api/admin/v1/users/{id}/permission", b.auth(b.handleUserSetPermission))
	mux.HandleFunc("DELETE /api/admin/v1/users/{id}/2fa", b.auth(b.handleUserReset2FA))
	mux.HandleFunc("DELETE /api/admin/v1/users/{id}/passkeys", b.auth(b.handleUserResetPasskeys))
	mux.HandleFunc("DELETE /api/admin/v1/users/{id}", b.auth(b.handleUserDelete))
	mux.HandleFunc("GET /api/admin/v1/users/{id}/closet", b.auth(b.handleAdminClosetList))
	mux.HandleFunc("PUT /api/admin/v1/users/{id}/closet/{cid}", b.auth(b.handleAdminClosetRename))
	mux.HandleFunc("DELETE /api/admin/v1/users/{id}/closet/{cid}", b.auth(b.handleAdminClosetRemove))
	// Player management (B3, blessing 玩家管理 parity).
	mux.HandleFunc("GET /api/admin/v1/players", b.auth(b.handleAdminPlayers))
	mux.HandleFunc("PUT /api/admin/v1/players/{pid}/name", b.auth(b.handleAdminPlayerRename))
	mux.HandleFunc("PUT /api/admin/v1/players/{pid}/owner", b.auth(b.handleAdminPlayerOwner))
	mux.HandleFunc("PUT /api/admin/v1/players/{pid}/textures", b.auth(b.handleAdminPlayerTextures))
	mux.HandleFunc("DELETE /api/admin/v1/players/{pid}", b.auth(b.handleAdminPlayerDelete))
	if b.union.Status != nil {
		mux.HandleFunc("GET /api/admin/v1/union/status", b.auth(b.unionGate(b.handleUnionStatus)))
		mux.HandleFunc("POST /api/admin/v1/union/rotation/resume", b.auth(b.unionGate(b.handleUnionRotationResume)))
		// B5.3 ops buttons + B5.4 blacklist proxy (each dep nil-checks by
		// route registration: they all ride the same MountUnion wiring).
		if b.union.ForceRotation != nil {
			mux.HandleFunc("POST /api/admin/v1/union/ops/key-update", b.auth(b.unionGate(b.handleUnionKeyUpdate)))
			mux.HandleFunc("POST /api/admin/v1/union/ops/serverlist", b.auth(b.unionGate(b.handleUnionServerList)))
			mux.HandleFunc("POST /api/admin/v1/union/ops/roster-sync", b.auth(b.unionGate(b.handleUnionRosterSync)))
			mux.HandleFunc("POST /api/admin/v1/union/ops/diagnose", b.auth(b.unionGate(b.handleUnionDiagnose)))
			mux.HandleFunc("GET /api/admin/v1/union/blacklist", b.auth(b.unionGate(b.handleUnionBlacklistQuery)))
			mux.HandleFunc("POST /api/admin/v1/union/blacklist", b.auth(b.unionGate(b.handleUnionBlacklistAdd)))
			mux.HandleFunc("PUT /api/admin/v1/union/blacklist/{id}/invalidate", b.auth(b.unionGate(b.handleUnionBlacklistRelease)))
			mux.HandleFunc("DELETE /api/admin/v1/union/blacklist/{id}", b.auth(b.unionGate(b.handleUnionBlacklistDelete)))
		}
	}
	// OIDC client management (works regardless of module flag; the shared
	// launcher client deletion is guarded by sharedClientID).
	mux.HandleFunc("GET /api/admin/v1/oidc/clients", b.auth(b.handleOIDCClientsList))
	mux.HandleFunc("POST /api/admin/v1/oidc/clients", b.auth(b.handleOIDCClientsCreate))
	mux.HandleFunc("DELETE /api/admin/v1/oidc/clients/{id}", b.auth(b.handleOIDCClientsDelete))
	// SEO / appearance / themes (phase 3).
	if b.appearance != nil {
		mux.HandleFunc("GET /api/admin/v1/seo", b.auth(b.handleSEOGet))
		mux.HandleFunc("POST /api/admin/v1/seo", b.auth(b.handleSEOSave))
		mux.HandleFunc("POST /api/admin/v1/seo/oneclick", b.auth(b.handleSEOOneClick))
		mux.HandleFunc("GET /api/admin/v1/appearance", b.auth(b.handleAppearanceGet))
		mux.HandleFunc("POST /api/admin/v1/appearance", b.auth(b.handleAppearanceSave))
		mux.HandleFunc("GET /api/admin/v1/themes", b.auth(b.handleThemesList))
		if b.appearance.ThemeMarket != nil {
			b.mountThemeMarket(mux)
		}
	}
	// Plugin host (v0.3.0): list for any admin, mutations super-admin only.
	if b.plugins != nil {
		mux.HandleFunc("GET /api/admin/v1/plugins", b.auth(b.handlePluginsList))
		mux.HandleFunc("GET /api/admin/v1/plugins/{name}/config", b.auth(b.handlePluginConfigGet))
		mux.HandleFunc("POST /api/admin/v1/plugins/guards/bypass", b.auth(b.handlePluginGuardBypass))
		mux.HandleFunc("POST /api/admin/v1/plugins/{name}/rollback", b.auth(b.handlePluginRollback))
		mux.HandleFunc("DELETE /api/admin/v1/plugins/{name}", b.auth(b.handlePluginUninstall))
		mux.HandleFunc("GET /api/admin/v1/market/catalog", b.auth(b.handleMarketCatalog))
		mux.HandleFunc("POST /api/admin/v1/market/install", b.auth(b.handleMarketInstall))
		mux.HandleFunc("POST /api/admin/v1/market/upload", b.auth(b.handleMarketUpload))
		mux.HandleFunc("PUT /api/admin/v1/plugins/{name}/config", b.auth(b.handlePluginConfigSave))
		mux.HandleFunc("POST /api/admin/v1/plugins/{name}/{action}", b.auth(b.handlePluginAction))
	}
	if b.Jobs != nil {
		mux.HandleFunc("GET /api/admin/v1/jobs", b.auth(b.handleJobsList))
		mux.HandleFunc("GET /api/admin/v1/jobs/{id}", b.auth(b.handleJobGet))
		mux.HandleFunc("DELETE /api/admin/v1/jobs/{id}", b.auth(b.handleJobDelete))
		mux.HandleFunc("POST /api/admin/v1/jobs/{id}/cancel", b.auth(b.handleJobCancel))
		mux.HandleFunc("POST /api/admin/v1/jobs/{id}/resume", b.auth(b.handleJobResume))
		mux.HandleFunc("POST /api/admin/v1/jobs/retry-failed", b.auth(b.handleJobsRetryFailed))
		mux.HandleFunc("POST /api/admin/v1/jobs/delete-failed", b.auth(b.handleJobsDeleteFailed))
	}
	// 1 MiB body cap (review B P2) — admin JSON endpoints included. Package
	// uploads are the exception: each one declares its own ceiling in the
	// handler, and a request truncated here never reaches it, so the operator
	// sees "bad body" instead of the size limit they were told about.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && !packageUploadRoutes[r.URL.Path] {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		mux.ServeHTTP(w, r)
	})
}

// packageUploadRoutes lists the admin paths that carry a file rather than a
// JSON document. Membership is what keeps the handler-side limit honest; the
// test in upload_cap_test.go walks the registered routes and fails if one of
// them parses a multipart form without being listed here.
var packageUploadRoutes = map[string]bool{
	"/api/admin/v1/market/upload": true, // plugin package
	"/api/admin/v1/themes/upload": true, // theme pack
}

// sessionCookieName is the site session cookie webapi issues (same name the
// oidc package reads — see oidc.sessionCookie).
const sessionCookieName = "skin_session"

// actorUIDKey carries the acting admin uid into handlers so audit rows are
// attributed to the real account on session-authenticated calls; the token
// path keeps uid 0 (system/API actor).
type actorUIDKey struct{}

// actorUID returns the session-authenticated admin's uid (0 = token/API path).
func actorUID(r *http.Request) int64 {
	uid, _ := r.Context().Value(actorUIDKey{}).(int64)
	return uid
}

// sessionAdmin resolves the caller's web session to an admin account
// (users.permission > 0 — banned/normal sessions do not qualify). Package
// var per the oidc.sessionCookie precedent so the middleware is testable
// without a DB; the default body is store-backed (queries live in store:
// SessionUser + UserPermission).
var sessionAdmin = func(r *http.Request, st *store.Mysql) (int64, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return 0, false
	}
	uid, err := st.SessionUser(r.Context(), c.Value)
	if err != nil || uid <= 0 {
		return 0, false
	}
	perm, err := st.UserPermission(r.Context(), uid)
	if err != nil || perm <= 0 {
		return 0, false
	}
	return uid, true
}

// auth enforces admin access: EITHER a valid admin web session OR the shared
// admin token for a request with no non-empty session cookie (constant-time
// compare; empty token = token path locked, unchanged behavior). A non-empty
// session cookie makes the request session-only: invalid, expired, banned and
// non-admin sessions get the same 403 as a wrong token and never fall back to
// machine mode.
func (b *Backend) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hasSessionCookie := false
		for _, c := range r.Cookies() {
			if c.Name == sessionCookieName && c.Value != "" {
				hasSessionCookie = true
				break
			}
		}
		got := r.Header.Get("X-Admin-Token")
		validToken := b.AdminTok != "" && subtle.ConstantTimeCompare([]byte(got), []byte(b.AdminTok)) == 1
		if !hasSessionCookie && validToken {
			// A token alone is a machine call, so the audit actor stays uid 0.
			next(w, r)
			return
		}
		// The panel attaches its stored token to every request. When a session
		// cookie rides along, the human wins: retain their audit identity and
		// pending-verification verdict, and refuse rather than downgrade a bad
		// browser session to the machine channel.
		if uid, ok := sessionAdmin(r, b.Store); ok {
			if b.pendingRefusal(w, r, uid) {
				return
			}
			if uid > 0 && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && !origingate.SameOrigin(r) {
				writeErrCode(w, http.StatusForbidden, "origin check failed", i18n.MsgOriginMismatch)
				return
			}
			next(w, r.WithContext(context.WithValue(r.Context(), actorUIDKey{}, uid)))
			return
		}
		// Through the helper, not a hand-written body: a response built with
		// w.Write is invisible to the envelope gate.
		if validToken {
			// A valid token cannot rescue a bad browser session. Keep the
			// existing web-session-required refusal for this hybrid request.
			writeErrCode(w, http.StatusForbidden,
				"a valid admin web session is required (super admin web session actions never use X-Admin-Token)",
				i18n.MsgWebSessionRequired)
			return
		}
		writeErrCode(w, http.StatusForbidden, "admin token invalid", i18n.MsgAdminTokenInvalid)
	}
}

// pendingRefusal answers true when it already answered the request. A session
// that resolves to an admin who still owes the verification click may not act
// as that account — including through the hybrid path where the panel also
// sent the admin token, because there the person is the actor. The machine
// path with no session is not refused: that is the operator's own credential,
// and an unverified mailbox must not become a way to lose the site.
func (b *Backend) pendingRefusal(w http.ResponseWriter, r *http.Request, uid int64) bool {
	if b.VerifyGate == nil || !b.VerifyGate(r.Context(), uid) {
		return false
	}
	// Through the helper, not a hand-written body: a response built with
	// w.Write is invisible to the envelope gate.
	writeErrCode(w, http.StatusForbidden,
		"email verification is required before this account can be used",
		i18n.MsgEmailVerifyRequired)
	return true
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// handleOverview: counters powering the dashboard header.
func (b *Backend) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	weak, _ := b.Store.WeakHashCount(ctx)
	users, _ := b.Store.CountUsers(ctx)
	players, _ := b.Store.CountPlayers(ctx)
	textures, _ := b.Store.CountTextures(ctx)
	// Storage usage (B1): textures dir walk injected by main; a failure
	// degrades to null (UI shows "—") and never blocks the counters.
	var storageBytes interface{}
	if b.StorageBytes != nil {
		if n, err := b.StorageBytes(); err == nil {
			storageBytes = n
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"users": users, "players": players, "textures": textures,
		"weakHashUsers":      weak, // 「弱哈希余量」看板核心指标
		"signKeyFingerprint": b.Ygg.SignerFingerprint(),
		"storageBytes":       storageBytes,
	})
}

// handleStatus: read-only runtime facts for the 运行状态 page — build
// version, Go version, database server version and engine, applied-migration watermark,
// and which optional modules are mounted (union / appearance / oidc are
// wiring-time facts, so no extra deps needed beyond the existing fields).
func (b *Backend) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dbVer, err := b.Store.ServerVersion(ctx)
	if err != nil {
		dbVer = "?" // degraded display; the page still renders
	}
	migVer, err := b.Store.MigrationVersion(ctx)
	if err != nil {
		migVer = "?"
	}
	mailFails := 0
	if n, ferr := b.Store.CountMailFailuresSince(ctx, time.Now().UTC().Add(-24*time.Hour)); ferr == nil {
		mailFails = n
	}
	hostname, _ := os.Hostname()
	container := "host"
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		container = "kubernetes"
	} else if _, err := os.Stat("/.dockerenv"); err == nil {
		container = "docker"
	}
	started := ""
	uptime := int64(0)
	if !b.StartedAt.IsZero() {
		started = b.StartedAt.UTC().Format(time.RFC3339)
		uptime = int64(time.Since(b.StartedAt).Seconds())
	}
	envName := b.Environment
	if envName == "" {
		envName = "production"
	}
	fingerprint := ""
	if b.Ygg != nil {
		fingerprint = b.Ygg.SignerFingerprint()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version":         b.Version,
		"goVersion":       runtime.Version(),
		"dbVersion":       dbVer,
		"dbEngine":        string(b.Store.Engine()),
		"migration":       migVer,
		"mailFailures24h": mailFails,
		"build": map[string]string{
			"version": b.Version,
			"commit":  b.BuildCommit,
			"time":    b.BuildTime,
			"branch":  b.BuildBranch,
		},
		"runtime": map[string]interface{}{
			"goVersion":     runtime.Version(),
			"os":            runtime.GOOS,
			"arch":          runtime.GOARCH,
			"hostname":      hostname,
			"container":     container,
			"pid":           os.Getpid(),
			"startedAt":     started,
			"uptimeSeconds": uptime,
		},
		"environment": map[string]string{
			"name":          envName,
			"siteName":      b.SiteName,
			"baseURL":       b.BaseURL,
			"listen":        b.Listen,
			"dataDir":       b.DataDir,
			"migrationsDir": b.MigrationsDir,
		},
		"modules": map[string]bool{
			"union":      b.union.Status != nil,
			"appearance": b.appearance != nil,
			"oidc":       b.OIDCEnabled,
		},
		"signKeyFingerprint": fingerprint,
	})
}

func (b *Backend) handleUsers(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	rows, total, err := b.Store.AdminUsers(r.Context(), r.URL.Query().Get("q"), page, 50)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"users": rows, "total": total, "page": page})
}

// GET /api/admin/v1/textures?page=&q=&type=&state=
// `type` and `state` are matched against a fixed set, so anything else simply
// does not filter; `q` is escaped as a LIKE pattern by the store.
func (b *Backend) handleTextures(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	q := r.URL.Query()
	rows, total, err := b.Store.AdminTextures(r.Context(),
		q.Get("q"), q.Get("type"), q.Get("state"), page, 50)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"textures": rows, "total": total, "page": page})
}

// GET /api/admin/v1/audit?page=&q=&action= — the operator's "who did what"
// lookup. `q` covers actor nickname, action and detail; `action` is an exact
// match picked from the names this log actually contains (also returned, so
// the picker never offers an action that cannot be found).
func (b *Backend) handleAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	const auditPerPage = 100
	rows, total, err := b.Store.AdminAudit(r.Context(), q.Get("q"), q.Get("action"), page, auditPerPage)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	actions, err := b.Store.AuditActions(r.Context())
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"audit": rows, "total": total, "page": page, "actions": actions,
	})
}

// handleAccessLogs pages the observability table (access_logs): web +
// launcher logins, Yggdrasil server traffic, Union traffic. Filters: kind
// (exact, "" = all) and q (substring over who/ip/detail).
func (b *Backend) handleAccessLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	rows, total, err := b.Store.ListAccessLogs(r.Context(), q.Get("kind"), q.Get("q"), page, 50)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"logs": rows, "total": total, "page": page})
}
