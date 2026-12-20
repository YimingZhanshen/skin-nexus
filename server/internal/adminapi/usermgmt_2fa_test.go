package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
)

func admin2FAStore(t *testing.T) *store.Mysql {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "admin2fa.db"), nil)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := migrate.ApplySQLDirTracked(m.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "account-secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	m.SetAccountSecrets(box)
	return m
}

func enableTOTPFor(t *testing.T, st *store.Mysql, uid int64) {
	t.Helper()
	ctx := context.Background()
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceBackupCodes(ctx, uid, []string{"hash-a", "hash-b"}); err != nil {
		t.Fatal(err)
	}
}

func TestAdminReset2FA(t *testing.T) {
	st := admin2FAStore(t)
	ctx := context.Background()
	admin, err := st.CreateUserAdmin(ctx, "admin@example.test", "Admin", "hash", 3)
	if err != nil {
		t.Fatal(err)
	}
	target, err := st.CreateUser(ctx, "target@example.test", "Target", "hash", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	enableTOTPFor(t, st, target)
	b := New(st, nil)

	reset := func(actor, id int64, rawID string) *httptest.ResponseRecorder {
		path := "/api/admin/v1/users/" + rawID + "/2fa"
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		req.SetPathValue("id", rawID)
		req = req.WithContext(context.WithValue(req.Context(), actorUIDKey{}, actor))
		rec := httptest.NewRecorder()
		b.handleUserReset2FA(rec, req)
		return rec
	}

	// Bad id.
	if rec := reset(admin, 0, "abc"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "common.bad_id") {
		t.Fatalf("bad id = %d %s", rec.Code, rec.Body.String())
	}
	// Unknown user: a real admin is stopped by the inline guard's lookup; the
	// machine path (actor 0) reaches the handler's own 404.
	if rec := reset(admin, 0, "999999"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "user.not_found") {
		t.Fatalf("unknown user = %d %s", rec.Code, rec.Body.String())
	}
	if rec := reset(0, 0, "999999"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "user.not_found") {
		t.Fatalf("unknown user (machine) = %d %s", rec.Code, rec.Body.String())
	}
	// Self edit is refused by the inline guard.
	if rec := reset(admin, 0, strconv.FormatInt(admin, 10)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin.self_edit_forbidden") {
		t.Fatalf("self reset = %d %s", rec.Code, rec.Body.String())
	}
	// Rank guard: an equal-ranked admin cannot reset a peer.
	peer, err := st.CreateUserAdmin(ctx, "peer@example.test", "Peer", "hash", 3)
	if err != nil {
		t.Fatal(err)
	}
	enableTOTPFor(t, st, admin)
	if rec := reset(peer, 0, strconv.FormatInt(admin, 10)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin.rank_required") {
		t.Fatalf("rank reset = %d %s", rec.Code, rec.Body.String())
	}
	if on, err := st.TOTPEnabled(ctx, admin); err != nil || !on {
		t.Fatalf("rank-guarded reset touched the peer's TOTP: on=%v err=%v", on, err)
	}

	// The real reset clears enrollment + backup codes, notifies and audits.
	if rec := reset(admin, 0, strconv.FormatInt(target, 10)); rec.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body.String())
	}
	if on, err := st.TOTPEnabled(ctx, target); err != nil || on {
		t.Fatalf("TOTP still enabled after reset: on=%v err=%v", on, err)
	}
	if left, err := st.CountBackupCodesLeft(ctx, target); err != nil || left != 0 {
		t.Fatalf("backup codes left = %d err=%v", left, err)
	}
	var notes int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = 'security.totp_reset'`, target).Scan(&notes); err != nil {
		t.Fatal(err)
	}
	if notes != 1 {
		t.Fatalf("reset notifications = %d, want 1", notes)
	}
	var audits int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_log WHERE actor_uid = ? AND action = 'user_2fa_reset'`, admin).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("reset audit rows = %d, want 1", audits)
	}

	// A second reset answers conflict: nothing left to reset.
	if rec := reset(admin, 0, strconv.FormatInt(target, 10)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "totp.not_enabled") {
		t.Fatalf("second reset = %d %s", rec.Code, rec.Body.String())
	}

	// A pending-only setup is cleared as well (and still answers conflict,
	// because nothing was confirmed).
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePendingTOTP(ctx, target, secret); err != nil {
		t.Fatal(err)
	}
	if rec := reset(admin, 0, strconv.FormatInt(target, 10)); rec.Code != http.StatusConflict {
		t.Fatalf("pending reset = %d %s", rec.Code, rec.Body.String())
	}
	if on, err := st.TOTPEnabled(ctx, target); err != nil || on {
		t.Fatalf("pending reset left an enabled row: %v %v", on, err)
	}
}
