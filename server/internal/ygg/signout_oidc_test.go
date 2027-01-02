package ygg

// Signout is the launcher's "kill every credential of this account" call.
// OIDC access/refresh tokens are resolved through the injected dual-state
// resolver and are invisible to the opaque-token store, so SignOut must ask
// the OIDC layer to revoke them and leave an audit trace when that fails.

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSignOutRevokesOidcGrantsAfterPasswordCheck(t *testing.T) {
	api, _ := newTestAPI(t)
	var got []int64
	api.svc.OnSignOut = func(_ context.Context, uid int64) error {
		got = append(got, uid)
		return nil
	}

	api.svc.SignOut(context.Background(), "steve", "wrong-password")
	if len(got) != 0 {
		t.Fatalf("wrong password reached OIDC revoke: %v", got)
	}

	api.svc.SignOut(context.Background(), "steve", "pw-ok")
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("signout OIDC revoke calls = %v, want [1]", got)
	}

	// The HTTP contract stays 204 even when the hook fails.
	api.svc.now = func() time.Time { return time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC) }
	api.svc.OnSignOut = func(context.Context, int64) error { return errors.New("oidc ledger unavailable") }
	rec := do(t, api.Handler(), "POST", "/api/yggdrasil/authserver/signout",
		`{"username":"steve","password":"pw-ok"}`, nil)
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("signout with failing hook = %d %q, want 204 empty", rec.Code, rec.Body.String())
	}
}

func TestSignOutAuditsOidcRevocationFailure(t *testing.T) {
	api, _ := newTestAPI(t)
	type auditRow struct {
		action string
		detail map[string]any
	}
	var rows []auditRow
	api.svc.Audit = func(_ context.Context, _ int64, action string, detail any) {
		m, _ := detail.(map[string]any)
		rows = append(rows, auditRow{action: action, detail: m})
	}
	api.svc.OnSignOut = func(context.Context, int64) error { return errors.New("oidc ledger unavailable") }

	api.svc.SignOut(context.Background(), "steve", "pw-ok")
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	if rows[0].action != "ygg_signout_oidc_revoke_failed" {
		t.Fatalf("audit action = %q", rows[0].action)
	}
	if rows[0].detail["error"] != "oidc ledger unavailable" {
		t.Fatalf("audit detail = %v", rows[0].detail)
	}
}
