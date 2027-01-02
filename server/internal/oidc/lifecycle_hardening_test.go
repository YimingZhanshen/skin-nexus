package oidc

// Regression tests for the 2027-01 audit fixes around token lifecycle:
// revocation (#2), introspection (#3), device-code redemption (#4a/#4b),
// profile ownership on approval (#5a), auth_time preservation (#5d) and
// compensation of failed token responses (#17).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const lhScope = "openid offline_access Yggdrasil.PlayerProfiles.Select Yggdrasil.Server.Join"

func lhDeviceStart(t *testing.T, h http.Handler, clientID, scope string) (string, string) {
	t.Helper()
	rec := form(t, h, "POST", "/device_authorization", url.Values{
		"client_id": {clientID},
		"scope":     {scope},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("device_authorization = %d %s", rec.Code, rec.Body.String())
	}
	var da struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &da); err != nil {
		t.Fatalf("device_authorization body: %v", err)
	}
	if da.DeviceCode == "" || da.UserCode == "" {
		t.Fatalf("device_authorization missing codes: %s", rec.Body.String())
	}
	return da.DeviceCode, da.UserCode
}

func lhJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response is not JSON (%d): %v body=%q", rec.Code, err, rec.Body.String())
	}
	return out
}

func lhToken(t *testing.T, h http.Handler, vals url.Values) (int, map[string]any, string) {
	t.Helper()
	rec := form(t, h, "POST", "/oauth/token", vals)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body, rec.Body.String()
}

func lhBasicToken(t *testing.T, h http.Handler, clientID, secret string, vals url.Values) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, secret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body, rec.Body.String()
}

func lhIntrospect(t *testing.T, h http.Handler, clientID, secret, token string) map[string]any {
	t.Helper()
	req := httptest.NewRequest("POST", "/oauth/introspect", strings.NewReader(url.Values{"token": {token}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, secret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("introspect = %d %s", rec.Code, rec.Body.String())
	}
	return lhJSON(t, rec)
}

func lhFaultyProvider(t *testing.T) (*Provider, *memBackend, *atomic.Bool) {
	t.Helper()
	b := newMemBackend()
	failUser := &atomic.Bool{}
	p, err := New(b, ProfileSource{
		Players: func(context.Context, int64) ([]PlayerBrief, error) {
			return []PlayerBrief{
				{ID: 7, UUID: "aabbccdd00112233445566778899aaab", Name: "Steve"},
				{ID: 8, UUID: "bbccdd00112233445566778899aabbcc", Name: "Alex"},
			}, nil
		},
		User: func(context.Context, int64) (UserBrief, error) {
			if failUser.Load() {
				return UserBrief{}, errors.New("injected userinfo failure")
			}
			return UserBrief{ID: 42, Nickname: "ymzs", Email: "u@example.com", EmailVerified: true}, nil
		},
	}, Config{Issuer: "https://skin.test", Key: testKey(t), SharedClientID: "2", LoginURL: "https://skin.test/login"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SeedSharedClient(context.Background()); err != nil {
		t.Fatal(err)
	}
	return p, b, failUser
}

func TestRevokeRefreshTokenRevokesLedger(t *testing.T) {
	p, b := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	if err := b.SaveRefreshToken(ctx, RefreshTokenRecord{
		Token: "rt-revoke-me", UserID: 42, ClientID: "2",
		Scopes: []string{"openid", "offline_access"}, SelectedPID: 7,
		AuthTime: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour), CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	rec := form(t, h, "POST", "/revoke", url.Values{
		"token": {"rt-revoke-me"}, "token_type_hint": {"refresh_token"}, "client_id": {"2"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke refresh = %d %s", rec.Code, rec.Body.String())
	}
	after, err := b.GetRefreshToken(ctx, "rt-revoke-me")
	if err != nil {
		t.Fatal(err)
	}
	if !after.Revoked {
		t.Fatal("refresh token row is still live after /revoke returned 200")
	}
	code, body, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {"rt-revoke-me"},
	})
	if code != http.StatusBadRequest || body["error"] != "invalid_grant" || body["access_token"] != nil {
		t.Fatalf("refresh after revoke = %d %s, want 400 invalid_grant", code, raw)
	}
	// RFC 7009: revoking again stays a 200 no-op.
	again := form(t, h, "POST", "/revoke", url.Values{
		"token": {"rt-revoke-me"}, "token_type_hint": {"refresh_token"}, "client_id": {"2"},
	})
	if again.Code != http.StatusOK {
		t.Fatalf("second revoke = %d %s", again.Code, again.Body.String())
	}
}

func TestIntrospectionReportsRevokedAccessInactive(t *testing.T) {
	p, b := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	if err := b.EnsureOidcClient(ctx, ClientRecord{
		ID: "conf-introspect", Name: "Confidential introspection client", SecretHash: "s3cret",
		GrantTypes: []string{"urn:ietf:params:oauth:grant-type:device_code", "refresh_token"},
	}); err != nil {
		t.Fatal(err)
	}
	dc, uc := lhDeviceStart(t, h, "2", lhScope)
	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatal(err)
	}
	code, tok, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	})
	if code != http.StatusOK {
		t.Fatalf("device token = %d %s", code, raw)
	}
	access, _ := tok["access_token"].(string)
	claims := decodeJWTClaims(t, access)
	jti, _ := claims["jti"].(string)
	if access == "" || jti == "" {
		t.Fatalf("token response missing access/jti: %s", raw)
	}

	active := lhIntrospect(t, h, "conf-introspect", "s3cret", access)
	if active["active"] != true {
		t.Fatalf("live token introspection active=%v, want true (%v)", active["active"], active)
	}
	if active["sub"] != "42" || active["client_id"] != "2" || active["jti"] != jti ||
		active["iss"] != "https://skin.test" {
		t.Fatalf("active introspection missing standard claims: %v", active)
	}
	if sc, _ := active["scope"].(string); !strings.Contains(sc, "openid") || !strings.Contains(sc, "offline_access") {
		t.Fatalf("active introspection scope = %q", active["scope"])
	}
	if exp, _ := active["exp"].(float64); exp <= float64(time.Now().Unix()) {
		t.Fatalf("active introspection exp = %v, want in the future", active["exp"])
	}
	if iat, _ := active["iat"].(float64); iat <= 0 {
		t.Fatalf("active introspection iat = %v", active["iat"])
	}

	rev := form(t, h, "POST", "/revoke", url.Values{
		"token": {access}, "token_type_hint": {"access_token"}, "client_id": {"2"},
	})
	if rev.Code != http.StatusOK {
		t.Fatalf("revoke access = %d %s", rev.Code, rev.Body.String())
	}
	inactive := lhIntrospect(t, h, "conf-introspect", "s3cret", access)
	if inactive["active"] != false {
		t.Fatalf("revoked token introspection active=%v, want false (%v)", inactive["active"], inactive)
	}
	if _, hasSub := inactive["sub"]; hasSub {
		t.Fatalf("inactive introspection leaked sub: %v", inactive)
	}
}

func TestExpiredApprovedDeviceCannotRedeem(t *testing.T) {
	p, b := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	dc, uc := lhDeviceStart(t, h, "2", lhScope)
	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	rec := b.devices[dc]
	rec.ExpiresAt = time.Now().Add(-time.Minute)
	b.devices[dc] = rec
	b.mu.Unlock()

	code, body, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	})
	if code != http.StatusBadRequest || body["error"] != "expired_token" || body["access_token"] != nil {
		t.Fatalf("expired approved device poll = %d %s, want 400 expired_token", code, raw)
	}
	b.mu.Lock()
	_, stillThere := b.devices[dc]
	tokens := len(b.tokens)
	b.mu.Unlock()
	if !stillThere || tokens != 0 {
		t.Fatalf("expired poll changed ledger: row_exists=%v access_rows=%d", stillThere, tokens)
	}
}

func TestDeviceGrantSurvivesUnauthenticatedClientPoll(t *testing.T) {
	p, b := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	if err := b.EnsureOidcClient(ctx, ClientRecord{
		ID: "conf-device", Name: "Confidential device client", SecretHash: "s3cret",
		GrantTypes: []string{"urn:ietf:params:oauth:grant-type:device_code", "refresh_token"},
	}); err != nil {
		t.Fatal(err)
	}
	dc, uc := lhDeviceStart(t, h, "conf-device", lhScope)
	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatal(err)
	}

	// No secret: the poll must fail at client authentication and leave the
	// approved grant untouched.
	badCode, badBody, _ := lhToken(t, h, url.Values{
		"client_id": {"conf-device"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	})
	if badCode != http.StatusUnauthorized || badBody["error"] != "invalid_client" {
		t.Fatalf("unauthenticated poll = %d %v, want 401 invalid_client", badCode, badBody["error"])
	}
	b.mu.Lock()
	_, stillThere := b.devices[dc]
	b.mu.Unlock()
	if !stillThere {
		t.Fatal("unauthenticated poll consumed the approved device grant")
	}

	// Correct Basic credentials redeem it exactly once.
	vals := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	}
	goodCode, goodBody, raw := lhBasicToken(t, h, "conf-device", "s3cret", vals)
	if goodCode != http.StatusOK || goodBody["access_token"] == nil || goodBody["refresh_token"] == nil {
		t.Fatalf("authenticated poll after failed unauthenticated one = %d %s", goodCode, raw)
	}
	replayCode, replayBody, replayRaw := lhBasicToken(t, h, "conf-device", "s3cret", vals)
	if replayCode != http.StatusBadRequest || replayBody["access_token"] != nil {
		t.Fatalf("replay of redeemed device grant = %d %s, want 400 without tokens", replayCode, replayRaw)
	}
}

func TestRefreshRotationPreservesAuthTime(t *testing.T) {
	p, b := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	oldAuth := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	if err := b.SaveRefreshToken(ctx, RefreshTokenRecord{
		Token: "rt-authtime", UserID: 42, ClientID: "2",
		Scopes: []string{"openid", "offline_access"}, SelectedPID: 7,
		AuthTime: oldAuth, ExpiresAt: time.Now().Add(24 * time.Hour), CreatedAt: oldAuth,
	}); err != nil {
		t.Fatal(err)
	}
	code, tok, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {"rt-authtime"},
	})
	if code != http.StatusOK {
		t.Fatalf("first refresh = %d %s", code, raw)
	}
	id1, _ := tok["id_token"].(string)
	at1, _ := decodeJWTClaims(t, id1)["auth_time"].(float64)
	if at1 == 0 {
		t.Fatalf("first refresh id_token has no auth_time")
	}
	newRT, _ := tok["refresh_token"].(string)
	rotated, err := b.GetRefreshToken(ctx, newRT)
	if err != nil {
		t.Fatal(err)
	}
	if !rotated.AuthTime.Equal(oldAuth) {
		t.Fatalf("rotated refresh AuthTime = %s, want preserved %s", rotated.AuthTime.Format(time.RFC3339), oldAuth.Format(time.RFC3339))
	}
	code2, tok2, raw2 := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {newRT},
	})
	if code2 != http.StatusOK {
		t.Fatalf("second refresh = %d %s", code2, raw2)
	}
	id2, _ := tok2["id_token"].(string)
	at2, _ := decodeJWTClaims(t, id2)["auth_time"].(float64)
	if at2 != at1 {
		t.Fatalf("auth_time drifted across rotation: first=%v second=%v (seeded=%d)", at1, at2, oldAuth.Unix())
	}
}

func TestRefreshFailureCompensatesRotation(t *testing.T) {
	p, b, failUser := lhFaultyProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	dc, uc := lhDeviceStart(t, h, "2", lhScope)
	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatal(err)
	}
	code, tok, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	})
	if code != http.StatusOK {
		t.Fatalf("initial device token = %d %s", code, raw)
	}
	oldRT, _ := tok["refresh_token"].(string)
	oldAT, _ := tok["access_token"].(string)
	oldJTI, _ := decodeJWTClaims(t, oldAT)["jti"].(string)
	if oldRT == "" || oldJTI == "" {
		t.Fatalf("initial grant missing tokens: %s", raw)
	}

	failUser.Store(true)
	fcode, fbody, fraw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {oldRT},
	})
	if fcode != http.StatusInternalServerError || fbody["error"] != "server_error" || fbody["refresh_token"] != nil {
		t.Fatalf("refresh with injected ID-token failure = %d %s", fcode, fraw)
	}

	old, err := b.GetRefreshToken(ctx, oldRT)
	if err != nil {
		t.Fatal(err)
	}
	if old.Revoked {
		t.Fatal("failed refresh response left the old refresh token revoked")
	}
	b.mu.Lock()
	liveRefresh := []string{}
	for k, r := range b.refresh {
		if !r.Revoked {
			liveRefresh = append(liveRefresh, k)
		}
	}
	liveAccess := []string{}
	for jti, r := range b.tokens {
		if r.RevokedAt.IsZero() {
			liveAccess = append(liveAccess, jti)
		}
	}
	b.mu.Unlock()
	if len(liveRefresh) != 1 || liveRefresh[0] != oldRT {
		t.Fatalf("live refresh rows after failed refresh = %v, want only old token", liveRefresh)
	}
	if len(liveAccess) != 1 || liveAccess[0] != oldJTI {
		t.Fatalf("live access rows after failed refresh = %v, want only %s", liveAccess, oldJTI)
	}

	failUser.Store(false)
	retryCode, retryBody, retryRaw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {oldRT},
	})
	if retryCode != http.StatusOK || retryBody["access_token"] == nil || retryBody["refresh_token"] == nil {
		t.Fatalf("retry with the old refresh token after transient failure = %d %s", retryCode, retryRaw)
	}
}

func TestDeviceIssuanceFailureRestoresGrant(t *testing.T) {
	p, b, failUser := lhFaultyProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	dc, uc := lhDeviceStart(t, h, "2", lhScope)
	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatal(err)
	}
	vals := url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	}
	failUser.Store(true)
	fcode, fbody, fraw := lhToken(t, h, vals)
	if fcode != http.StatusInternalServerError || fbody["error"] != "server_error" {
		t.Fatalf("device poll with injected ID-token failure = %d %s", fcode, fraw)
	}
	b.mu.Lock()
	restored, exists := b.devices[dc]
	liveAccess, liveRefresh := 0, 0
	for _, r := range b.tokens {
		if r.RevokedAt.IsZero() {
			liveAccess++
		}
	}
	for _, r := range b.refresh {
		if !r.Revoked {
			liveRefresh++
		}
	}
	b.mu.Unlock()
	if !exists || !restored.Done || restored.UserID != 42 || restored.SelectedPID != 7 {
		t.Fatalf("failed device token response lost the approved grant: exists=%v rec=%+v", exists, restored)
	}
	if liveAccess != 0 || liveRefresh != 0 {
		t.Fatalf("failed device token response left live tokens: access=%d refresh=%d", liveAccess, liveRefresh)
	}
	failUser.Store(false)
	retryCode, retryBody, retryRaw := lhToken(t, h, vals)
	if retryCode != http.StatusOK || retryBody["access_token"] == nil || retryBody["refresh_token"] == nil {
		t.Fatalf("retry of restored device grant = %d %s", retryCode, retryRaw)
	}
	replayCode, replayBody, replayRaw := lhToken(t, h, vals)
	if replayCode != http.StatusBadRequest || replayBody["access_token"] != nil {
		t.Fatalf("replay after successful redemption = %d %s", replayCode, replayRaw)
	}
}

func TestApproveDeviceRejectsForeignProfile(t *testing.T) {
	p, b := testProvider(t)
	p.SessionResolver = func(context.Context, string) (int64, error) { return 42, nil }
	h := p.Wrap(http.NotFoundHandler())
	ctx := context.Background()
	dc, uc := lhDeviceStart(t, h, "2", lhScope)

	if err := p.ApproveDevice(ctx, 42, uc, 999); err == nil {
		t.Fatal("ApproveDevice accepted pid=999, which is not a player of uid 42")
	}
	req := httptest.NewRequest("POST", "/api/v1/oidc/device/submit",
		strings.NewReader(`{"user_code":"`+uc+`","decision":"approve","pid":999}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	req.AddCookie(&http.Cookie{Name: "skin_session", Value: "s1"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	body := lhJSON(t, w)
	if body["ok"] == true {
		t.Fatalf("device submit accepted a foreign pid: %s", w.Body.String())
	}
	b.mu.Lock()
	rec := b.devices[dc]
	b.mu.Unlock()
	if rec.Done || rec.UserID != 0 || rec.SelectedPID != 0 {
		t.Fatalf("rejected approval mutated the device row: %+v", rec)
	}

	if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
		t.Fatalf("owner profile approval failed: %v", err)
	}
	code, tok, raw := lhToken(t, h, url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
	})
	if code != http.StatusOK {
		t.Fatalf("poll after valid approval = %d %s", code, raw)
	}
	access, _ := tok["access_token"].(string)
	sel, ok := decodeJWTClaims(t, access)["selectedProfile"].(map[string]any)
	if !ok || sel["name"] != "Steve" {
		t.Fatalf("access token selectedProfile = %v, want Steve", decodeJWTClaims(t, access)["selectedProfile"])
	}
}
