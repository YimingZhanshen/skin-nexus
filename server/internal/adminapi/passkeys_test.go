package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
)

func TestAdminResetPasskeys(t *testing.T) {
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
	for _, cid := range []string{"reset-pk-1", "reset-pk-2"} {
		if _, err := st.CreatePasskey(ctx, store.Passkey{UID: target, CredentialID: cid, PublicKey: `{}`, Name: cid}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CreatePasskeyCeremony(ctx, strings.Repeat("a", 64), target, "register", `{}`, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreatePasskey(ctx, store.Passkey{UID: admin, CredentialID: "admin-pk", PublicKey: `{}`, Name: "Admin key"}); err != nil {
		t.Fatal(err)
	}
	b := New(st, nil)

	reset := func(actor int64, rawID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/admin/v1/users/"+rawID+"/passkeys", nil)
		req.SetPathValue("id", rawID)
		req = req.WithContext(context.WithValue(req.Context(), actorUIDKey{}, actor))
		rec := httptest.NewRecorder()
		b.handleUserResetPasskeys(rec, req)
		return rec
	}

	if rec := reset(admin, "abc"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "common.bad_id") {
		t.Fatalf("bad id = %d %s", rec.Code, rec.Body.String())
	}
	if rec := reset(admin, "999999"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "user.not_found") {
		t.Fatalf("unknown user = %d %s", rec.Code, rec.Body.String())
	}
	if rec := reset(0, "999999"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "user.not_found") {
		t.Fatalf("unknown user (machine) = %d %s", rec.Code, rec.Body.String())
	}
	if rec := reset(admin, strconv.FormatInt(admin, 10)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin.self_edit_forbidden") {
		t.Fatalf("self reset = %d %s", rec.Code, rec.Body.String())
	}
	peer, err := st.CreateUserAdmin(ctx, "peer@example.test", "Peer", "hash", 3)
	if err != nil {
		t.Fatal(err)
	}
	if rec := reset(peer, strconv.FormatInt(admin, 10)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin.rank_required") {
		t.Fatalf("rank reset = %d %s", rec.Code, rec.Body.String())
	}
	if n, err := st.CountPasskeys(ctx, admin); err != nil || n != 1 {
		t.Fatalf("rank-guarded reset touched the peer's passkeys: n=%d err=%v", n, err)
	}

	// The real reset clears credentials and pending ceremonies, notifies and audits.
	rec := reset(admin, strconv.FormatInt(target, 10))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":2`) {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body.String())
	}
	if left, err := st.CountPasskeys(ctx, target); err != nil || left != 0 {
		t.Fatalf("passkeys left after reset = %d err=%v", left, err)
	}
	var ceremonies int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM passkey_ceremonies WHERE uid = ?`, target).Scan(&ceremonies); err != nil || ceremonies != 0 {
		t.Fatalf("ceremonies left after reset = %d err=%v", ceremonies, err)
	}
	var notes int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = 'security.passkeys_reset'`, target).Scan(&notes); err != nil || notes != 1 {
		t.Fatalf("reset notifications = %d err=%v, want 1", notes, err)
	}
	var audits int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_log WHERE actor_uid = ? AND action = 'user_passkeys_reset'`, admin).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("reset audit rows = %d err=%v, want 1", audits, err)
	}

	// Resetting a user with no passkeys is an idempotent success with no side effects.
	rec = reset(admin, strconv.FormatInt(target, 10))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":0`) {
		t.Fatalf("second reset = %d %s", rec.Code, rec.Body.String())
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = 'security.passkeys_reset'`, target).Scan(&notes); err != nil || notes != 1 {
		t.Fatalf("second reset added a notification: %d err=%v", notes, err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE actor_uid = ? AND action = 'user_passkeys_reset'`, admin).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("second reset added an audit row: %d err=%v", audits, err)
	}

	// AdminUsers exposes the per-row passkey count.
	if _, err := st.CreatePasskey(ctx, store.Passkey{UID: target, CredentialID: "reset-pk-3", PublicKey: `{}`, Name: "again"}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.AdminUsers(ctx, "target", 1, 50)
	if err != nil || len(rows) != 1 || rows[0]["passkeyCount"] != 1 {
		t.Fatalf("AdminUsers passkeyCount = %+v err=%v", rows, err)
	}
}

func TestPasskeyEnabledSettingRequiresSupportedSiteURL(t *testing.T) {
	st := admin2FAStore(t)
	b := New(st, nil)
	prev := siteurl.Get()
	t.Cleanup(func() { siteurl.Set(prev) })

	put := func(value string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/api/admin/v1/settings",
			strings.NewReader(`{"key":"passkey_enabled","value":"`+value+`"}`))
		b.handleSettingsPut(rec, r)
		return rec
	}
	stored := func() string {
		v, _, err := st.GetOption(context.Background(), "passkey_enabled")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// https host accepted; turning it off is always accepted.
	siteurl.Set("https://skin.test")
	if rec := put("1"); rec.Code != http.StatusOK || stored() != "1" {
		t.Fatalf("enable on https = %d %s stored=%q", rec.Code, rec.Body.String(), stored())
	}
	if rec := put("0"); rec.Code != http.StatusOK || stored() != "0" {
		t.Fatalf("disable = %d %s stored=%q", rec.Code, rec.Body.String(), stored())
	}

	// Plain http (non-localhost) is refused and the stored value stays off.
	siteurl.Set("http://example.test")
	if rec := put("1"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "passkey.site_unsupported") {
		t.Fatalf("enable on http = %d %s", rec.Code, rec.Body.String())
	}
	if stored() != "0" {
		t.Fatalf("rejected enable still stored %q", stored())
	}

	// IP literals are refused even over https; http://localhost is the local exception.
	siteurl.Set("https://192.0.2.10")
	if rec := put("1"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "passkey.site_unsupported") {
		t.Fatalf("enable on IP = %d %s", rec.Code, rec.Body.String())
	}
	siteurl.Set("http://localhost:8080")
	if rec := put("1"); rec.Code != http.StatusOK || stored() != "1" {
		t.Fatalf("enable on localhost = %d %s", rec.Code, rec.Body.String())
	}

	// Empty siteurl falls back to the backend BaseURL; both empty is refused.
	siteurl.Set("")
	b.BaseURL = "http://example.test"
	if rec := put("1"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "passkey.site_unsupported") {
		t.Fatalf("enable on BaseURL http = %d %s", rec.Code, rec.Body.String())
	}
	b.BaseURL = ""
	if rec := put("1"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "passkey.site_unsupported") {
		t.Fatalf("enable without any site URL = %d %s", rec.Code, rec.Body.String())
	}
}
