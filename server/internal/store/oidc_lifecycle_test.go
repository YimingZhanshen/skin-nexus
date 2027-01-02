package store

// Regression tests for the OIDC ledger compensation primitives added for
// audit #17: UnrotateRefreshToken and RestoreDeviceAuth.

import (
	"context"
	"errors"
	"testing"
	"time"

	"skin-nexus/server/internal/oidc"
)

func TestUnrotateRefreshTokenRespectsConcurrentRevocation(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := context.Background()
	uid := newMeasureUser(t, s, "unrotate@example.org", "unrotate1")
	now := time.Now().UTC()
	old := oidc.RefreshTokenRecord{
		Token: "rt-unrotate-old", UserID: uid, ClientID: "2",
		Scopes: []string{"openid", "offline_access"}, AuthTime: now,
		ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now,
	}
	if err := s.SaveRefreshToken(ctx, old); err != nil {
		t.Fatal(err)
	}

	new1 := old
	new1.Token = "rt-unrotate-new1"
	if err := s.RotateRefreshToken(ctx, old, new1); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetRefreshToken(ctx, "rt-unrotate-old"); !got.Revoked {
		t.Fatal("rotation did not revoke the old refresh token")
	}
	if err := s.UnrotateRefreshToken(ctx, "rt-unrotate-old", "rt-unrotate-new1"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetRefreshToken(ctx, "rt-unrotate-old"); err != nil || got.Revoked {
		t.Fatalf("old token after compensation: revoked=%v err=%v, want live", got.Revoked, err)
	}
	if _, err := s.GetRefreshToken(ctx, "rt-unrotate-new1"); !errors.Is(err, oidc.ErrNotFound) {
		t.Fatalf("undelivered replacement still present: err=%v, want ErrNotFound", err)
	}

	// Second round: a user-wide revocation lands on top of the rotation. The
	// compensation must delete the replacement but never resurrect the old
	// token (that would undo a password-change sign-out).
	new2 := old
	new2.Token = "rt-unrotate-new2"
	if err := s.RotateRefreshToken(ctx, old, new2); err != nil {
		t.Fatalf("second rotation: %v", err)
	}
	if err := s.RevokeUserRefreshTokens(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if err := s.UnrotateRefreshToken(ctx, "rt-unrotate-old", "rt-unrotate-new2"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetRefreshToken(ctx, "rt-unrotate-old"); err != nil || !got.Revoked {
		t.Fatalf("old token after user-wide revocation: revoked=%v err=%v, want still revoked", got.Revoked, err)
	}
	if _, err := s.GetRefreshToken(ctx, "rt-unrotate-new2"); !errors.Is(err, oidc.ErrNotFound) {
		t.Fatalf("orphan replacement still present: err=%v, want ErrNotFound", err)
	}
}

func TestRestoreDeviceAuthRoundTrip(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := context.Background()
	uid := newMeasureUser(t, s, "restore@example.org", "restore1")
	now := time.Now().UTC().Truncate(time.Second)
	rec := oidc.DeviceAuthRecord{
		DeviceCode: "dc-restore-1", UserCode: "ABCD-EFGH", ClientID: "2",
		Scopes:    []string{"openid", "offline_access", "Yggdrasil.PlayerProfiles.Select"},
		ExpiresAt: now.Add(10 * time.Minute), Done: true, UserID: uid,
		SelectedPID: 77, AuthTime: now, CreatedAt: now,
	}
	if err := s.SaveDeviceAuth(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeDeviceAuth(ctx, rec.DeviceCode); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDeviceAuthByDeviceCode(ctx, rec.DeviceCode); !errors.Is(err, oidc.ErrNotFound) {
		t.Fatalf("consumed row still readable: %v", err)
	}
	if err := s.RestoreDeviceAuth(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDeviceAuthByDeviceCode(ctx, rec.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Done || got.Denied || got.UserID != uid || got.SelectedPID != 77 ||
		!got.ExpiresAt.Equal(rec.ExpiresAt) || !got.AuthTime.Equal(rec.AuthTime) || len(got.Scopes) != 3 {
		t.Fatalf("restored device row differs: %+v", got)
	}
	if byCode, err := s.GetDeviceAuthByUserCode(ctx, rec.UserCode); err != nil || byCode.DeviceCode != rec.DeviceCode {
		t.Fatalf("user_code lookup after restore: %+v err=%v", byCode, err)
	}
	// Idempotent second restore, then the grant is still redeemable once.
	if err := s.RestoreDeviceAuth(ctx, rec); err != nil {
		t.Fatalf("idempotent restore: %v", err)
	}
	if err := s.ConsumeDeviceAuth(ctx, rec.DeviceCode); err != nil {
		t.Fatalf("redeem after restore: %v", err)
	}
}

// #1/#23: deleting a player revokes every OIDC access/refresh grant bound to
// that profile in the same transaction, while other profiles' grants stay
// live. Revoking (instead of detaching to NULL) prevents the old token from
// joining as, or refreshing into, another owned profile.
func TestDeletePlayerRevokesBoundOidcGrants(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := context.Background()
	owner := newMeasureUser(t, s, "detach@example.org", "detach1")
	pid, _, err := s.CreatePlayer(ctx, owner, "DetachMe")
	if err != nil {
		t.Fatal(err)
	}
	otherPID, _, err := s.CreatePlayer(ctx, owner, "KeepMe")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, rec := range []oidc.AccessTokenRecord{
		{JTI: "detach-a1", UserID: owner, ClientID: "2", Scopes: []string{"openid"}, SelectedPID: pid, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
		{JTI: "detach-a2", UserID: owner, ClientID: "2", Scopes: []string{"openid"}, SelectedPID: otherPID, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
	} {
		if err := s.SaveAccessToken(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range []oidc.RefreshTokenRecord{
		{Token: "detach-r1", UserID: owner, ClientID: "2", Scopes: []string{"openid", "offline_access"}, SelectedPID: pid, AuthTime: now, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now},
		{Token: "detach-r2", UserID: owner, ClientID: "2", Scopes: []string{"openid", "offline_access"}, SelectedPID: otherPID, AuthTime: now, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now},
	} {
		if err := s.SaveRefreshToken(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.AdminDeletePlayer(ctx, pid); err != nil {
		t.Fatal(err)
	}
	at, err := s.GetAccessToken(ctx, "detach-a1")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := s.GetRefreshToken(ctx, "detach-r1")
	if err != nil {
		t.Fatal(err)
	}
	if at.RevokedAt.IsZero() {
		t.Fatalf("access token bound to the deleted player is still live: %+v", at)
	}
	if !rt.Revoked {
		t.Fatalf("refresh token bound to the deleted player is still live: %+v", rt)
	}
	if err := s.RotateRefreshToken(ctx, rt, oidc.RefreshTokenRecord{
		Token: "detach-r1-new", UserID: owner, ClientID: "2",
		Scopes: []string{"openid", "offline_access"}, SelectedPID: otherPID,
		AuthTime: now, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now,
	}); !errors.Is(err, oidc.ErrNotFound) {
		t.Fatalf("revoked refresh token rotated: err=%v, want ErrNotFound", err)
	}
	atOther, err := s.GetAccessToken(ctx, "detach-a2")
	if err != nil {
		t.Fatal(err)
	}
	rtOther, err := s.GetRefreshToken(ctx, "detach-r2")
	if err != nil {
		t.Fatal(err)
	}
	if atOther.SelectedPID != otherPID || rtOther.SelectedPID != otherPID {
		t.Fatalf("unrelated selection was cleared: access=%d refresh=%d want %d", atOther.SelectedPID, rtOther.SelectedPID, otherPID)
	}
	if !atOther.RevokedAt.IsZero() || rtOther.Revoked {
		t.Fatalf("unrelated profile's grants were revoked: accessRevokedAt=%v refreshRevoked=%v", atOther.RevokedAt, rtOther.Revoked)
	}
}

// #16: the OIDC ledgers must shed rows that can no longer be used, while
// keeping live tokens, in-progress logins and recently issued codes.
func TestPurgeExpiredOIDCMatchesRetention(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := context.Background()
	uid := newMeasureUser(t, s, "purge@example.org", "purge1")
	now := time.Now().UTC().Truncate(time.Second)

	for _, rec := range []oidc.AccessTokenRecord{
		{JTI: "purge-a-old", UserID: uid, ClientID: "2", Scopes: []string{"openid"}, ExpiresAt: now.Add(-time.Hour), CreatedAt: now.Add(-2 * time.Hour)},
		{JTI: "purge-a-live", UserID: uid, ClientID: "2", Scopes: []string{"openid"}, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
	} {
		if err := s.SaveAccessToken(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range []oidc.RefreshTokenRecord{
		{Token: "purge-r-old", UserID: uid, ClientID: "2", Scopes: []string{"openid", "offline_access"}, AuthTime: now.Add(-48 * time.Hour), ExpiresAt: now.Add(-time.Hour), CreatedAt: now.Add(-48 * time.Hour)},
		{Token: "purge-r-live", UserID: uid, ClientID: "2", Scopes: []string{"openid", "offline_access"}, AuthTime: now, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now},
		// A revoked row that has not expired yet must stay: refresh replay
		// detection and introspection rely on it still existing.
		{Token: "purge-r-revoked", UserID: uid, ClientID: "2", Scopes: []string{"openid"}, AuthTime: now, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now, Revoked: true},
	} {
		if err := s.SaveRefreshToken(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range []oidc.DeviceAuthRecord{
		{DeviceCode: "purge-d-old", UserCode: "OLD1-AAAA", ClientID: "2", Scopes: []string{"openid"}, ExpiresAt: now.Add(-time.Minute), CreatedAt: now.Add(-time.Hour)},
		{DeviceCode: "purge-d-live", UserCode: "LIVE-BBBB", ClientID: "2", Scopes: []string{"openid"}, ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now},
	} {
		if err := s.SaveDeviceAuth(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range []oidc.AuthRequestRecord{
		{ID: "purge-q-expired-code", ClientID: "2", Scopes: []string{"openid"}, Code: "code-expired-purge", CodeExpires: now.Add(-time.Minute), AuthTime: now.Add(-time.Hour), CreatedAt: now.Add(-time.Hour)},
		{ID: "purge-q-stale-pending", ClientID: "2", Scopes: []string{"openid"}, AuthTime: now.Add(-48 * time.Hour), CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "purge-q-recent-pending", ClientID: "2", Scopes: []string{"openid"}, AuthTime: now.Add(-time.Hour), CreatedAt: now.Add(-time.Hour)},
		{ID: "purge-q-live-code", ClientID: "2", Scopes: []string{"openid"}, Code: "code-live-purge", CodeExpires: now.Add(60 * time.Second), AuthTime: now, CreatedAt: now},
	} {
		if err := s.SaveAuthRequest(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	n, err := s.PurgeExpiredOIDC(ctx)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != 5 {
		t.Fatalf("purged %d rows, want 5 (expired access, refresh, device, dead code request, stale pending request)", n)
	}
	counts := map[string]int{"oidc_access_tokens": 1, "oidc_refresh_tokens": 2, "oidc_device_auth": 1, "oidc_auth_requests": 2}
	for table, want := range counts {
		var got int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s has %d rows after purge, want %d", table, got, want)
		}
	}
	if _, err := s.GetAccessToken(ctx, "purge-a-old"); !errors.Is(err, oidc.ErrNotFound) {
		t.Fatalf("expired access token survived: %v", err)
	}
	if _, err := s.GetAccessToken(ctx, "purge-a-live"); err != nil {
		t.Fatalf("live access token was purged: %v", err)
	}
	if got, err := s.GetRefreshToken(ctx, "purge-r-revoked"); err != nil || !got.Revoked {
		t.Fatalf("revoked-but-unexpired refresh row was purged or altered: %+v err=%v", got, err)
	}
	if _, err := s.GetDeviceAuthByDeviceCode(ctx, "purge-d-live"); err != nil {
		t.Fatalf("live device authorization was purged: %v", err)
	}
	for _, id := range []string{"purge-q-recent-pending", "purge-q-live-code"} {
		if _, err := s.GetAuthRequest(ctx, id); err != nil {
			t.Fatalf("usable auth request %s was purged: %v", id, err)
		}
	}
	if n, err := s.PurgeExpiredOIDC(ctx); err != nil || n != 0 {
		t.Fatalf("second purge = %d, %v; want 0, nil", n, err)
	}
}
