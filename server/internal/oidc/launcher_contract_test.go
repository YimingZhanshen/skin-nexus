package oidc

// Launcher compatibility regression tests derived from the two real player-side
// clients (SJMCL and the WZBC launcher) and the yggdrasil-connect reference.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/ygg"
)

const (
	launcherFullScope = "openid offline_access Yggdrasil.PlayerProfiles.Select Yggdrasil.Server.Join"
	launcherSteveUUID = "aabbccdd00112233445566778899aaab"
	launcherAlexUUID  = "bbccdd00112233445566778899aabbcc"
	launcherYggAud    = "https://skin.test/api/yggdrasil"
)

type launcherStore struct {
	user    ygg.User
	players map[string]ygg.Player
	joins   []ygg.JoinSession
}

func (s *launcherStore) UserByID(context.Context, int64) (ygg.User, error) { return s.user, nil }
func (s *launcherStore) UserByIdentifier(context.Context, string) (ygg.User, error) {
	return s.user, nil
}
func (s *launcherStore) UserPermission(context.Context, int64) (int, error) { return 0, nil }
func (s *launcherStore) VerifyPassword(context.Context, int64, string) (bool, error) {
	return false, nil
}
func (s *launcherStore) PlayersByUID(context.Context, int64) ([]ygg.Player, error) {
	out := make([]ygg.Player, 0, len(s.players))
	for _, p := range s.players {
		out = append(out, p)
	}
	return out, nil
}
func (s *launcherStore) PlayerByUUID(_ context.Context, uuid string) (ygg.Player, error) {
	if p, ok := s.players[uuid]; ok {
		return p, nil
	}
	return ygg.Player{}, ygg.ErrProfileNotFound
}
func (s *launcherStore) PlayerByName(context.Context, string) (ygg.Player, error) {
	return ygg.Player{}, ygg.ErrProfileNotFound
}
func (s *launcherStore) SaveToken(context.Context, ygg.Token) error { return nil }
func (s *launcherStore) TokenByAccess(context.Context, string) (ygg.Token, error) {
	return ygg.Token{}, ygg.ErrTokenInvalid
}
func (s *launcherStore) InvalidateToken(context.Context, string) error     { return nil }
func (s *launcherStore) InvalidateUserTokens(context.Context, int64) error { return nil }
func (s *launcherStore) SaveJoin(_ context.Context, j ygg.JoinSession) error {
	s.joins = append(s.joins, j)
	return nil
}
func (s *launcherStore) JoinByTokenServer(context.Context, string, string) (ygg.JoinSession, error) {
	return ygg.JoinSession{}, ygg.ErrTokenInvalid
}

func newLauncherProvider(t *testing.T, players []PlayerBrief) (*Provider, *memBackend) {
	t.Helper()
	b := newMemBackend()
	p, err := New(b, ProfileSource{
		Players: func(context.Context, int64) ([]PlayerBrief, error) { return players, nil },
		User: func(context.Context, int64) (UserBrief, error) {
			return UserBrief{ID: 42, Nickname: "ymzs", Email: "u@example.com", EmailVerified: true}, nil
		},
	}, Config{
		Issuer:         "https://skin.test",
		Key:            testKey(t),
		SharedClientID: "2",
		LoginURL:       "https://skin.test/login",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SeedSharedClient(context.Background()); err != nil {
		t.Fatal(err)
	}
	return p, b
}

// launcherIssue runs device_authorization -> ApproveDevice(pid) -> token poll.
func launcherIssue(t *testing.T, p *Provider, h http.Handler, scope string, pid int64) (access, refresh, id string, raw map[string]any) {
	t.Helper()
	rec := form(t, h, "POST", "/device_authorization", url.Values{"client_id": {"2"}, "scope": {scope}})
	if rec.Code != 200 {
		t.Fatalf("device_authorization(%q) = %d %s", scope, rec.Code, rec.Body.String())
	}
	var da struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &da); err != nil {
		t.Fatal(err)
	}
	if err := p.ApproveDevice(context.Background(), 42, da.UserCode, pid); err != nil {
		t.Fatalf("ApproveDevice(pid=%d): %v", pid, err)
	}
	r := form(t, h, "POST", "/oauth/token", url.Values{
		"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {da.DeviceCode},
	})
	if r.Code != 200 {
		t.Fatalf("token poll(pid=%d, scope=%q) = %d %s", pid, scope, r.Code, r.Body.String())
	}
	raw = map[string]any{}
	if err := json.Unmarshal(r.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	access, _ = raw["access_token"].(string)
	refresh, _ = raw["refresh_token"].(string)
	id, _ = raw["id_token"].(string)
	if access == "" || refresh == "" || id == "" {
		t.Fatalf("token response missing access/refresh/id_token: %v", raw)
	}
	return
}

func launcherRefresh(t *testing.T, h http.Handler, refresh string) map[string]any {
	t.Helper()
	r := form(t, h, "POST", "/oauth/token", url.Values{
		"client_id": {"2"}, "grant_type": {"refresh_token"}, "refresh_token": {refresh},
	})
	if r.Code != 200 {
		t.Fatalf("refresh = %d %s", r.Code, r.Body.String())
	}
	raw := map[string]any{}
	if err := json.Unmarshal(r.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func launcherUserinfo(t *testing.T, h http.Handler, access string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body, rec.Body.String()
}

func stringList(v any) ([]string, bool) {
	switch x := v.(type) {
	case string:
		return []string{x}, true
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case []string:
		return x, true
	default:
		return nil, false
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func assertNoProfileClaims(t *testing.T, label string, claims map[string]any) {
	t.Helper()
	if v, ok := claims["selectedProfile"]; ok {
		t.Errorf("%s leaks selectedProfile: %v", label, v)
	}
	if v, ok := claims["availableProfiles"]; ok {
		t.Errorf("%s leaks availableProfiles: %v", label, v)
	}
}

func assertProfileClaims(t *testing.T, label string, claims map[string]any, wantSelectedUUID string, wantAvailable int) {
	t.Helper()
	avail, ok := claims["availableProfiles"].([]any)
	if !ok || len(avail) != wantAvailable {
		t.Errorf("%s availableProfiles = %v, want %d entries", label, claims["availableProfiles"], wantAvailable)
	}
	sel, hasSel := claims["selectedProfile"]
	if wantSelectedUUID == "" {
		if hasSel {
			t.Errorf("%s unexpectedly has selectedProfile: %v", label, sel)
		}
		return
	}
	selMap, ok := sel.(map[string]any)
	if !ok || selMap["id"] != wantSelectedUUID {
		t.Errorf("%s selectedProfile = %v, want id %s", label, sel, wantSelectedUUID)
	}
}

func assertUserinfoAud(t *testing.T, label string, ui map[string]any) {
	t.Helper()
	aud, ok := stringList(ui["aud"])
	if !ok || len(aud) == 0 {
		t.Errorf("%s userinfo aud missing/empty: %v", label, ui["aud"])
		return
	}
	for _, want := range []string{launcherYggAud, "2"} {
		if !containsString(aud, want) {
			t.Errorf("%s userinfo aud = %v, missing %q", label, aud, want)
		}
	}
}

// TestLauncherDiscoveryContract checks the discovery fields both launchers
// deserialize as required.
func TestLauncherDiscoveryContract(t *testing.T) {
	p, _ := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	rec := form(t, h, "GET", "/.well-known/openid-configuration", nil)
	if rec.Code != 200 {
		t.Fatalf("discovery = %d %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{
		"issuer", "authorization_endpoint", "token_endpoint", "device_authorization_endpoint",
		"jwks_uri", "userinfo_endpoint", "scopes_supported", "subject_types_supported",
		"id_token_signing_alg_values_supported", "claims_supported", "shared_client_id",
		"token_endpoint_auth_methods_supported",
	} {
		if v, ok := doc[k]; !ok || v == nil {
			t.Errorf("discovery missing required key %q", k)
		}
	}
	for _, k := range []string{"device_authorization_endpoint", "token_endpoint", "jwks_uri"} {
		s, _ := doc[k].(string)
		if !strings.HasPrefix(s, "https://") {
			t.Errorf("SJMCL requires absolute https %s, got %q", k, s)
		}
	}
	scopes, _ := json.Marshal(doc["scopes_supported"])
	for _, want := range []string{"openid", "Yggdrasil.PlayerProfiles.Select", "Yggdrasil.Server.Join"} {
		if !strings.Contains(string(scopes), want) {
			t.Errorf("scopes_supported missing %q: %s", want, scopes)
		}
	}
	kr := form(t, h, "GET", "/keys", nil)
	if kr.Code != 200 {
		t.Fatalf("jwks = %d %s", kr.Code, kr.Body.String())
	}
	var jwks struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(kr.Body.Bytes(), &jwks); err != nil {
		t.Fatal(err)
	}
	if len(jwks.Keys) == 0 {
		t.Fatal("jwks has no keys")
	}
	for _, k := range []string{"alg", "kty", "e", "n"} {
		if _, ok := jwks.Keys[0][k]; !ok {
			t.Errorf("jwks[0] missing %q", k)
		}
	}
}

// TestLauncherTokenAndRefreshShape verifies the fields SJMCL/WZBC parse for
// device and refresh responses.
func TestLauncherTokenAndRefreshShape(t *testing.T) {
	p, _ := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	_, refresh, id, raw := launcherIssue(t, p, h, launcherFullScope, 7)
	for _, k := range []string{"access_token", "expires_in", "id_token", "refresh_token", "scope", "token_type"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("token response missing %q: %v", k, raw)
		}
	}
	if raw["token_type"] != "Bearer" {
		t.Errorf("token_type = %v, want Bearer", raw["token_type"])
	}
	claims := decodeJWTClaims(t, id)
	aud, ok := stringList(claims["aud"])
	if !ok || !containsString(aud, launcherYggAud) || !containsString(aud, "2") {
		t.Errorf("id_token aud = %v, want [%s 2]", claims["aud"], launcherYggAud)
	}
	if claims["sub"] != "42" || claims["iss"] != "https://skin.test" {
		t.Errorf("id_token iss/sub = %v/%v", claims["iss"], claims["sub"])
	}
	sel, ok := claims["selectedProfile"].(map[string]any)
	if !ok || sel["id"] != launcherSteveUUID {
		t.Errorf("id_token selectedProfile = %v, want Steve", claims["selectedProfile"])
	}

	rotated := launcherRefresh(t, h, refresh)
	at2, _ := rotated["access_token"].(string)
	rt2, _ := rotated["refresh_token"].(string)
	id2, _ := rotated["id_token"].(string)
	if at2 == "" || rt2 == "" || rt2 == refresh || id2 == "" {
		t.Fatalf("refresh did not rotate and keep token shape: %v", rotated)
	}
	if decodeJWTClaims(t, id2)["selectedProfile"] == nil {
		t.Errorf("refreshed id_token lost selectedProfile: %v", decodeJWTClaims(t, id2))
	}
	// WZBC silent refresh omits scope; SkinNexus must still rotate.
	r3 := form(t, h, "POST", "/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {rt2}, "client_id": {"2"},
	})
	if r3.Code != 200 {
		t.Fatalf("WZBC-style refresh = %d %s", r3.Code, r3.Body.String())
	}
}

// TestLauncherScopesGateProfileClaims covers #19, #20 and #22:
//   - openid-only tokens resolve as OIDC credentials but carry no profile
//     claims in id_token/userinfo, and cannot be used against Yggdrasil;
//   - Join without PlayerProfiles.Select cannot resolve as a Yggdrasil token;
//   - Read-only exposes availableProfiles but never selectedProfile;
//   - Select exposes both (real launchers request Select without Read);
//   - userinfo carries the non-empty audience WZBC requires;
//   - even a full-scope token that has no selected pid cannot join.
func TestLauncherScopesGateProfileClaims(t *testing.T) {
	p, _ := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	resolver := NewYggTokenResolver(p.backend, "https://skin.test", &p.cfg.Key.PublicKey, p.AccessTokenPolicy())
	ctx := context.Background()

	// A. openid (+offline_access) only.
	atOpen, rtOpen, idOpen, _ := launcherIssue(t, p, h, "openid offline_access", 7)
	assertNoProfileClaims(t, "openid-only id_token", decodeJWTClaims(t, idOpen))
	code, ui, body := launcherUserinfo(t, h, atOpen)
	if code != 200 {
		t.Fatalf("openid-only /userinfo = %d %s", code, body)
	}
	assertNoProfileClaims(t, "openid-only /userinfo", ui)
	assertUserinfoAud(t, "openid-only", ui)
	if got, err := resolver(ctx, atOpen); err == nil {
		t.Errorf("openid-only token must not resolve as Yggdrasil token: %+v", got)
	}
	rotOpen := launcherRefresh(t, h, rtOpen)
	if id2, _ := rotOpen["id_token"].(string); id2 == "" {
		t.Fatal("openid-only refresh missing id_token")
	} else {
		assertNoProfileClaims(t, "openid-only refreshed id_token", decodeJWTClaims(t, id2))
	}

	// B. Join without Select.
	atJoin, _, idJoin, _ := launcherIssue(t, p, h, "openid offline_access Yggdrasil.Server.Join", 7)
	assertNoProfileClaims(t, "Join-only id_token", decodeJWTClaims(t, idJoin))
	if got, err := resolver(ctx, atJoin); err == nil {
		t.Errorf("token with Server.Join but no PlayerProfiles.Select resolved: %+v", got)
	}

	// C. Read-only: availableProfiles only, never selectedProfile.
	atRead, _, idRead, _ := launcherIssue(t, p, h, "openid offline_access Yggdrasil.PlayerProfiles.Read", 7)
	assertProfileClaims(t, "Read-only id_token", decodeJWTClaims(t, idRead), "", 2)
	code, uiRead, bodyRead := launcherUserinfo(t, h, atRead)
	if code != 200 {
		t.Fatalf("Read-only /userinfo = %d %s", code, bodyRead)
	}
	assertProfileClaims(t, "Read-only /userinfo", uiRead, "", 2)
	assertUserinfoAud(t, "Read-only", uiRead)
	if got, err := resolver(ctx, atRead); err == nil {
		t.Errorf("Read-only token must not resolve as Yggdrasil join token: %+v", got)
	}

	// D. Select + Join: both claims, aud, and Yggdrasil join only as the
	// bound profile.
	atFull, _, idFull, _ := launcherIssue(t, p, h, launcherFullScope, 7)
	assertProfileClaims(t, "full-scope id_token", decodeJWTClaims(t, idFull), launcherSteveUUID, 2)
	code, uiFull, bodyFull := launcherUserinfo(t, h, atFull)
	if code != 200 {
		t.Fatalf("full-scope /userinfo = %d %s", code, bodyFull)
	}
	assertProfileClaims(t, "full-scope /userinfo", uiFull, launcherSteveUUID, 2)
	assertUserinfoAud(t, "full-scope", uiFull)
	tok, err := resolver(ctx, atFull)
	if err != nil {
		t.Fatalf("full-scope token resolver: %v", err)
	}
	if tok.UserID != 42 || tok.SelectedPID != 7 {
		t.Fatalf("resolved full-scope token = uid %d pid %d, want 42/7", tok.UserID, tok.SelectedPID)
	}
	st := &launcherStore{
		user: ygg.User{ID: 42, Nickname: "ymzs", EmailVerified: true, CanJoinServer: true},
		players: map[string]ygg.Player{
			launcherSteveUUID: {ID: 7, UID: 42, Name: "Steve", UUID: launcherSteveUUID},
			launcherAlexUUID:  {ID: 8, UID: 42, Name: "Alex", UUID: launcherAlexUUID},
		},
	}
	svc := ygg.NewService(st, nil)
	svc.SetTokenResolver(resolver)
	if err := svc.Join(ctx, atFull, launcherSteveUUID, "srv", "1.2.3.4"); err != nil {
		t.Fatalf("full-scope token joining its bound profile: %v", err)
	}
	if err := svc.Join(ctx, atFull, launcherAlexUUID, "srv", "1.2.3.4"); err != ygg.ErrPlayerMismatch {
		t.Fatalf("full-scope token joining another owned profile = %v, want mismatch", err)
	}
	if len(st.joins) != 1 || st.joins[0].UUID != launcherSteveUUID {
		t.Fatalf("join sessions = %+v, want only bound Steve", st.joins)
	}

	// E. Legacy/hand-issued full-scope token without a bound pid (SelectedPID=0)
	// must not be usable to join any owned profile.
	jti := "jti-launcher-unbound"
	claims := validAccessClaims(jti)
	signed := signedTestJWT(t, p.cfg.Key, claims)
	if err := p.backend.SaveAccessToken(ctx, AccessTokenRecord{
		JTI: jti, UserID: 42, ClientID: "2", Scopes: []string{ScopeYggdrasilJoin, ScopeYggdrasilSelect},
		SelectedPID: 0, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	unboundTok, err := resolver(ctx, signed)
	if err != nil {
		t.Fatalf("seeded full-scope token resolver: %v", err)
	}
	if unboundTok.SelectedPID != 0 {
		t.Fatalf("seeded token SelectedPID = %d, want 0", unboundTok.SelectedPID)
	}
	for _, uuid := range []string{launcherSteveUUID, launcherAlexUUID} {
		if err := svc.Join(ctx, signed, uuid, "srv", "1.2.3.4"); err != ygg.ErrPlayerMismatch {
			t.Errorf("unbound full-scope token joining %s = %v, want mismatch", uuid, err)
		}
	}
	if len(st.joins) != 1 {
		t.Fatalf("unbound token created join session: %d joins", len(st.joins))
	}
}

// TestDeviceApprovalRequiresBindableProfile covers #21: HTTP approval without a
// pid is rejected for multi-profile users before the device row mutates, a
// single-profile user is bound automatically, and a profile-less user cannot be
// approved.
func TestDeviceApprovalRequiresBindableProfile(t *testing.T) {
	ctx := context.Background()

	t.Run("multi-profile rejects missing or zero pid then accepts an owned pid", func(t *testing.T) {
		p, b := testProvider(t)
		p.SessionResolver = func(context.Context, string) (int64, error) { return 42, nil }
		h := p.Wrap(http.NotFoundHandler())
		for _, body := range []string{
			`{"user_code":"%s","decision":"approve"}`,
			`{"user_code":"%s","decision":"approve","pid":0}`,
		} {
			dc, uc := lhDeviceStart(t, h, "2", lhScope)
			req := httptest.NewRequest("POST", "/api/v1/oidc/device/submit", strings.NewReader(strings.Replace(body, "%s", uc, 1)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://example.com")
			req.AddCookie(&http.Cookie{Name: "skin_session", Value: "s1"})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			resp := lhJSON(t, w)
			if resp["ok"] == true || resp["error"] == nil || resp["error"] == "" {
				t.Fatalf("approve without pid accepted: %s", w.Body.String())
			}
			b.mu.Lock()
			rec := b.devices[dc]
			b.mu.Unlock()
			if rec.Done || rec.Denied || rec.UserID != 0 || rec.SelectedPID != 0 {
				t.Fatalf("rejected approval mutated device row: %+v", rec)
			}
			if err := p.ApproveDevice(ctx, 42, uc, 0); err == nil {
				t.Fatal("ApproveDevice accepted pid=0 for a multi-profile user")
			}
			b.mu.Lock()
			rec = b.devices[dc]
			b.mu.Unlock()
			if rec.Done || rec.SelectedPID != 0 {
				t.Fatalf("ApproveDevice(pid=0) mutated device row: %+v", rec)
			}
			// The same still-pending grant can be approved with an owned pid.
			if err := p.ApproveDevice(ctx, 42, uc, 7); err != nil {
				t.Fatalf("subsequent valid approval failed: %v", err)
			}
			code, tok, raw := lhToken(t, h, url.Values{
				"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
			})
			if code != http.StatusOK {
				t.Fatalf("poll after valid approval = %d %s", code, raw)
			}
			idToken, _ := tok["id_token"].(string)
			assertProfileClaims(t, "approved multi-profile id_token", decodeJWTClaims(t, idToken), launcherSteveUUID, 2)
			access, _ := tok["access_token"].(string)
			sel, _ := decodeJWTClaims(t, access)["selectedProfile"].(map[string]any)
			if sel["id"] != launcherSteveUUID {
				t.Fatalf("access token selectedProfile = %v, want Steve", sel)
			}
		}
	})

	t.Run("single-profile auto binds pid=0", func(t *testing.T) {
		p, b := newLauncherProvider(t, []PlayerBrief{{ID: 7, UUID: launcherSteveUUID, Name: "Steve"}})
		p.SessionResolver = func(context.Context, string) (int64, error) { return 42, nil }
		h := p.Wrap(http.NotFoundHandler())
		dc, uc := lhDeviceStart(t, h, "2", lhScope)
		req := httptest.NewRequest("POST", "/api/v1/oidc/device/submit", strings.NewReader(`{"user_code":"`+uc+`","decision":"approve"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
		req.AddCookie(&http.Cookie{Name: "skin_session", Value: "s1"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if body := lhJSON(t, w); body["ok"] != true {
			t.Fatalf("single-profile approve without pid = %s", w.Body.String())
		}
		b.mu.Lock()
		rec := b.devices[dc]
		b.mu.Unlock()
		if !rec.Done || rec.SelectedPID != 7 || rec.UserID != 42 {
			t.Fatalf("single-profile device row = %+v, want Done uid42 pid7", rec)
		}
		code, tok, raw := lhToken(t, h, url.Values{
			"client_id": {"2"}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {dc},
		})
		if code != http.StatusOK {
			t.Fatalf("single-profile poll = %d %s", code, raw)
		}
		idToken, _ := tok["id_token"].(string)
		assertProfileClaims(t, "single-profile id_token", decodeJWTClaims(t, idToken), launcherSteveUUID, 1)
	})

	t.Run("zero-profile cannot be approved", func(t *testing.T) {
		p, b := newLauncherProvider(t, nil)
		h := p.Wrap(http.NotFoundHandler())
		dc, uc := lhDeviceStart(t, h, "2", lhScope)
		if err := p.ApproveDevice(ctx, 42, uc, 0); err == nil {
			t.Fatal("ApproveDevice bound pid=0 for a user without profiles")
		}
		if err := p.ApproveDevice(ctx, 42, uc, 7); err == nil {
			t.Fatal("ApproveDevice accepted a pid for a user without profiles")
		}
		b.mu.Lock()
		rec := b.devices[dc]
		b.mu.Unlock()
		if rec.Done || rec.SelectedPID != 0 {
			t.Fatalf("profile-less rejection mutated device row: %+v", rec)
		}
	})

	t.Run("fallback page blocks approve without a selection", func(t *testing.T) {
		p, _ := testProvider(t)
		rec := httptest.NewRecorder()
		p.DeviceFormHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/device.html", nil))
		if rec.Code != 200 {
			t.Fatalf("fallback page = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `decision==="approve" && !sel`) {
			t.Fatal("fallback page no longer guards approve without a selected profile")
		}
	})
}

// TestUserinfoAcceptsAudienceClaimForOpaqueTokens ensures SetUserinfoFromToken
// adds the audience claim that WZBC's YggdrasilConnectClaims requires.
func TestUserinfoCarriesAudienceForWZBC(t *testing.T) {
	p, _ := testProvider(t)
	h := p.Wrap(http.NotFoundHandler())
	at, _, _, _ := launcherIssue(t, p, h, launcherFullScope, 7)
	code, ui, body := launcherUserinfo(t, h, at)
	if code != 200 {
		t.Fatalf("userinfo = %d %s", code, body)
	}
	t.Logf("userinfo body = %s", body)
	if ui["sub"] != "42" {
		t.Fatalf("userinfo sub = %v, want 42", ui["sub"])
	}
	assertUserinfoAud(t, "userinfo", ui)
}
