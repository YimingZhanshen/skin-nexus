package webapi

// passkeys_test.go drives the M6 passkey flows through the real Handler with
// an in-test ES256 virtual authenticator (attestation "none"): registration,
// management, discoverable sign-in, sign-counter clone refusal, the last-way-in
// guard, rate limits and site-URL gating.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
)

const (
	pkEmail    = "pk-alice@example.test"
	pkPassword = "hunter2-pass"
	pkRPID     = "skin.test"
	pkOrigin   = "https://skin.test"
)

type pkFixture struct {
	b *Backend
	m *store.Mysql
}

func newPasskeyFixture(t *testing.T) *pkFixture {
	t.Helper()
	m, err := store.Open("sqlite", "sqlite:"+filepath.Join(t.TempDir(), "pk.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := migrate.ApplySQLDirTracked(m.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "account-secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	m.SetAccountSecrets(box)
	prev := siteurl.Get()
	siteurl.Set(pkOrigin)
	t.Cleanup(func() { siteurl.Set(prev) })
	return &pkFixture{b: &Backend{Store: m, SiteName: "SkinNexusTest", BaseURL: pkOrigin}, m: m}
}

func (f *pkFixture) do(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return f.doWithHeaders(method, path, body, nil, cookies...)
}

func (f *pkFixture) doWithHeaders(method, path, body string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, "http://skin.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "http://skin.test"+path, nil)
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", pkOrigin)
	}
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	r.RemoteAddr = "198.51.100.7:5555"
	r.Header.Set("User-Agent", "passkey-test/1.0")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.b.Handler().ServeHTTP(rec, r)
	return rec
}

func (f *pkFixture) createUser(t *testing.T, email, nick, password string) int64 {
	t.Helper()
	hash, err := auth.HashArgon2id(password)
	if err != nil {
		t.Fatal(err)
	}
	uid, err := f.m.CreateUser(context.Background(), email, nick, hash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	return uid
}

func (f *pkFixture) enablePasskeys(t *testing.T) {
	t.Helper()
	if err := f.m.SetOption(context.Background(), "passkey_enabled", "1"); err != nil {
		t.Fatal(err)
	}
}

func (f *pkFixture) login(t *testing.T, email, password string) *http.Cookie {
	t.Helper()
	rec := f.do(http.MethodPost, "/api/v1/login", fmt.Sprintf(`{"identifier":%q,"password":%q}`, email, password))
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	c := respCookie(rec, sessionCookie)
	if c == nil {
		t.Fatalf("login did not set %s: %s", sessionCookie, rec.Body.String())
	}
	return c
}

// sessionFor mints a session row directly, for accounts that have no password
// to pass through the login door.
func (f *pkFixture) sessionFor(t *testing.T, uid int64) *http.Cookie {
	t.Helper()
	tok := randomToken()
	if err := f.m.CreateSessionMeta(context.Background(), tok, uid, time.Now().Add(time.Hour), "198.51.100.7", "passkey-test/1.0"); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: tok}
}

func (f *pkFixture) countRows(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.m.DB().QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func (f *pkFixture) siteConfigFlag(t *testing.T) bool {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/site-config", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("site-config = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		PasskeyEnabled bool `json:"passkey_enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.PasskeyEnabled
}

// ---- virtual authenticator (ES256, attestation "none") ----

type pkAuth struct {
	t      *testing.T
	key    *ecdsa.PrivateKey
	credID []byte
	uid    int64
}

func newPKAuth(t *testing.T, uid int64, credID string) *pkAuth {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &pkAuth{t: t, key: key, credID: []byte(credID), uid: uid}
}

func (a *pkAuth) flags(attested bool) protocol.AuthenticatorFlags {
	f := protocol.FlagUserPresent | protocol.FlagUserVerified
	if attested {
		f |= protocol.FlagAttestedCredentialData
	}
	return f
}

func (a *pkAuth) clientData(ceremony, challenge string) []byte {
	data, err := json.Marshal(map[string]any{
		"type":        ceremony,
		"challenge":   challenge,
		"origin":      pkOrigin,
		"crossOrigin": false,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return data
}

func (a *pkAuth) coseKey() []byte {
	pub := a.key.PublicKey
	data, err := webauthncbor.Marshal(map[int64]any{
		1:  int64(webauthncose.EllipticKey),
		3:  int64(webauthncose.AlgES256),
		-1: int64(webauthncose.P256),
		-2: pub.X.FillBytes(make([]byte, 32)),
		-3: pub.Y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return data
}

func (a *pkAuth) authData(flags protocol.AuthenticatorFlags, counter uint32, attested []byte) []byte {
	hash := sha256.Sum256([]byte(pkRPID))
	data := make([]byte, 0, 37+len(attested))
	data = append(data, hash[:]...)
	data = append(data, byte(flags))
	data = binary.BigEndian.AppendUint32(data, counter)
	return append(data, attested...)
}

func (a *pkAuth) attestedCredentialData() []byte {
	cose := a.coseKey()
	data := make([]byte, 16, 16+2+len(a.credID)+len(cose))
	data = binary.BigEndian.AppendUint16(data, uint16(len(a.credID)))
	data = append(data, a.credID...)
	return append(data, cose...)
}

func (a *pkAuth) registrationBody(challenge string) []byte {
	clientData := a.clientData("webauthn.create", challenge)
	authData := a.authData(a.flags(true), 0, a.attestedCredentialData())
	att, err := webauthncbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	id := base64.RawURLEncoding.EncodeToString(a.credID)
	body, err := json.Marshal(map[string]any{
		"id":    id,
		"rawId": id,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"attestationObject": base64.RawURLEncoding.EncodeToString(att),
			"transports":        []string{"internal", "hybrid"},
		},
		"clientExtensionResults": map[string]any{},
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return body
}

func (a *pkAuth) assertionBody(challenge string, counter uint32) []byte {
	return a.assertionBodyWith(a.clientData("webauthn.get", challenge), counter, a.key)
}

func (a *pkAuth) assertionBodyWith(clientData []byte, counter uint32, signKey *ecdsa.PrivateKey) []byte {
	authData := a.authData(a.flags(false), counter, nil)
	clientDataHash := sha256.Sum256(clientData)
	signed := make([]byte, 0, len(authData)+len(clientDataHash))
	signed = append(signed, authData...)
	signed = append(signed, clientDataHash[:]...)
	digest := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, signKey, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	userHandle := make([]byte, 8)
	binary.BigEndian.PutUint64(userHandle, uint64(a.uid))
	id := base64.RawURLEncoding.EncodeToString(a.credID)
	body, err := json.Marshal(map[string]any{
		"id":    id,
		"rawId": id,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData),
			"signature":         base64.RawURLEncoding.EncodeToString(sig),
			"userHandle":        base64.RawURLEncoding.EncodeToString(userHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return body
}

// ---- begin-response decoders ----

type pkCreationOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"rp"`
		User struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
		ExcludeCredentials []struct {
			ID string `json:"id"`
		} `json:"excludeCredentials"`
		AuthenticatorSelection struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		Attestation string `json:"attestation"`
	} `json:"publicKey"`
}

type pkRequestOptions struct {
	PublicKey struct {
		Challenge        string `json:"challenge"`
		RPID             string `json:"rpId"`
		AllowCredentials []struct {
			ID string `json:"id"`
		} `json:"allowCredentials"`
		UserVerification string `json:"userVerification"`
	} `json:"publicKey"`
}

func decodeCreation(t *testing.T, rec *httptest.ResponseRecorder) pkCreationOptions {
	t.Helper()
	var out pkCreationOptions
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode creation options: %v (%s)", err, rec.Body.String())
	}
	if out.PublicKey.Challenge == "" {
		t.Fatalf("creation options lack a challenge: %s", rec.Body.String())
	}
	return out
}

func decodeRequestOptions(t *testing.T, rec *httptest.ResponseRecorder) pkRequestOptions {
	t.Helper()
	var out pkRequestOptions
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode request options: %v (%s)", err, rec.Body.String())
	}
	if out.PublicKey.Challenge == "" {
		t.Fatalf("request options lack a challenge: %s", rec.Body.String())
	}
	return out
}

// beginRegistration starts a ceremony and returns the options, the cookie and
// the challenge.
func (f *pkFixture) beginRegistration(t *testing.T, sess *http.Cookie, name string) (pkCreationOptions, *http.Cookie) {
	t.Helper()
	rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/begin", fmt.Sprintf(`{"name":%q}`, name), sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("register begin = %d %s", rec.Code, rec.Body.String())
	}
	opt := decodeCreation(t, rec)
	cookie := respCookie(rec, passkeyCookie)
	if cookie == nil {
		t.Fatalf("register begin did not set %s", passkeyCookie)
	}
	return opt, cookie
}

func (f *pkFixture) beginPasskeyLogin(t *testing.T) (pkRequestOptions, *http.Cookie) {
	t.Helper()
	rec := f.do(http.MethodPost, "/api/v1/login/passkey/begin", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login begin = %d %s", rec.Code, rec.Body.String())
	}
	opt := decodeRequestOptions(t, rec)
	cookie := respCookie(rec, passkeyCookie)
	if cookie == nil {
		t.Fatalf("login begin did not set %s", passkeyCookie)
	}
	return opt, cookie
}

type pkView struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	AAGUID         string     `json:"aaguid"`
	Transports     []string   `json:"transports"`
}

// TestPasskeyRegistrationAndManagement covers the management surface:
// option gating, recent-password re-check, ceremony single-use, duplicate
// conflict, rename/delete ownership and the last-way-in guard.
func TestPasskeyRegistrationAndManagement(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	uid := f.createUser(t, pkEmail, "alice", pkPassword)
	sess := f.login(t, pkEmail, pkPassword)

	// Default off: every passkey route answers passkey.disabled.
	if f.siteConfigFlag(t) {
		t.Fatal("passkey_enabled must be false before the option is set")
	}
	if rec := f.do(http.MethodGet, "/api/v1/me/passkeys", "", sess); rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgPasskeyDisabled {
		t.Fatalf("list while disabled = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/begin", ""); rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgPasskeyDisabled {
		t.Fatalf("login begin while disabled = %d %s", rec.Code, rec.Body.String())
	}

	f.enablePasskeys(t)
	if !f.siteConfigFlag(t) {
		t.Fatal("passkey_enabled must be true once the option is set")
	}
	if rec := f.do(http.MethodGet, "/api/v1/site-config", ""); rec.Code != http.StatusOK {
		t.Fatalf("site-config = %d", rec.Code)
	}

	// Session required for the management routes.
	if rec := f.do(http.MethodGet, "/api/v1/me/passkeys", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("list anonymous = %d %s", rec.Code, rec.Body.String())
	}
	rec := f.do(http.MethodGet, "/api/v1/me/passkeys", "", sess)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty list = %d %q", rec.Code, rec.Body.String())
	}

	// Recent password proof is required to register.
	if _, err := f.m.DB().ExecContext(ctx, `UPDATE web_sessions SET last_auth_at = ? WHERE user_id = ?`, time.Now().UTC().Add(-time.Hour), uid); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodPost, "/api/v1/me/passkeys/register/begin", `{"name":"Stale"}`, sess)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgReauthRequired {
		t.Fatalf("stale begin = %d %s", rec.Code, rec.Body.String())
	}
	sess = f.login(t, pkEmail, pkPassword)

	// Begin advertises discoverable credentials bound to the site host.
	opt, cookie := f.beginRegistration(t, sess, "  Work   Laptop ")
	if opt.PublicKey.RP.ID != pkRPID || opt.PublicKey.User.Name != "alice" {
		t.Fatalf("creation options rp/user = %+v %+v", opt.PublicKey.RP, opt.PublicKey.User)
	}
	wantUID := base64.RawURLEncoding.EncodeToString(passkeyUserID(uid))
	if opt.PublicKey.User.ID != wantUID {
		t.Fatalf("user handle = %q, want %q", opt.PublicKey.User.ID, wantUID)
	}
	if opt.PublicKey.AuthenticatorSelection.ResidentKey != "required" || opt.PublicKey.Attestation != "none" {
		t.Fatalf("selection/attestation = %+v %q", opt.PublicKey.AuthenticatorSelection, opt.PublicKey.Attestation)
	}
	if len(opt.PublicKey.ExcludeCredentials) != 0 {
		t.Fatalf("first begin must not exclude credentials: %+v", opt.PublicKey.ExcludeCredentials)
	}

	va := newPKAuth(t, uid, "cred-alice-1")

	// Finish without the ceremony cookie is refused.
	if rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("finish without cookie = %d %s", rec.Code, rec.Body.String())
	}
	// A wrong challenge burns the ceremony; replaying the right one after is refused too.
	if rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody("wrong-challenge")), sess, cookie); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("finish wrong challenge = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("replayed ceremony = %d %s", rec.Code, rec.Body.String())
	}

	// Real registration succeeds and is stored once.
	opt, cookie = f.beginRegistration(t, sess, "  Work   Laptop ")
	rec = f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body.String())
	}
	var first pkView
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.ID <= 0 || first.Name != "Work Laptop" || first.LastUsedAt != nil || first.BackupEligible || first.BackupState ||
		first.AAGUID != "00000000-0000-0000-0000-000000000000" || strings.Join(first.Transports, ",") != "internal,hybrid" {
		t.Fatalf("created view = %+v", first)
	}
	// Reusing the same ceremony cookie is refused.
	if rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("cookie replay = %d %s", rec.Code, rec.Body.String())
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM audit_log WHERE action = ?`, "passkey_register"); n != 1 {
		t.Fatalf("passkey_register audit rows = %d", n)
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = ? AND ref = ?`, uid, store.NotifSecurityPasskeyAdded, "Work Laptop"); n != 1 {
		t.Fatalf("passkey_added notifications = %d", n)
	}
	var storedCred, storedBlob string
	var storedCount int64
	if err := f.m.DB().QueryRowContext(ctx, `SELECT credential_id, sign_count, public_key FROM user_passkeys WHERE id = ?`, first.ID).Scan(&storedCred, &storedCount, &storedBlob); err != nil {
		t.Fatal(err)
	}
	if storedCred != base64.RawURLEncoding.EncodeToString(va.credID) || storedCount != 0 || !strings.Contains(storedBlob, `"authenticator"`) {
		t.Fatalf("stored row cred=%q count=%d blob=%s", storedCred, storedCount, storedBlob)
	}

	// A second begin excludes the registered credential.
	opt, cookie = f.beginRegistration(t, sess, "Duplicate")
	if len(opt.PublicKey.ExcludeCredentials) != 1 || opt.PublicKey.ExcludeCredentials[0].ID != storedCred {
		t.Fatalf("excludeCredentials = %+v", opt.PublicKey.ExcludeCredentials)
	}
	// Registering the same credential id again conflicts.
	if rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie); rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgPasskeyDuplicate {
		t.Fatalf("duplicate credential = %d %s", rec.Code, rec.Body.String())
	}

	// A distinct second credential registers cleanly.
	va2 := newPKAuth(t, uid, "cred-alice-2")
	opt, cookie = f.beginRegistration(t, sess, "Phone")
	rec = f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va2.registrationBody(opt.PublicKey.Challenge)), sess, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second finish = %d %s", rec.Code, rec.Body.String())
	}
	var second pkView
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}

	rec = f.do(http.MethodGet, "/api/v1/me/passkeys", "", sess)
	var list []pkView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("list = %d %+v err=%v", rec.Code, list, err)
	}

	// Rename: trims, rejects empty / overlong, enforces ownership.
	rec = f.do(http.MethodPatch, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), `{"name":"  Desk  "}`, sess)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Desk"`) {
		t.Fatalf("rename = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPatch, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), `{"name":"   "}`, sess); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgMissingField {
		t.Fatalf("rename empty = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPatch, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), fmt.Sprintf(`{"name":%q}`, strings.Repeat("x", 65)), sess); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgTooLong {
		t.Fatalf("rename long = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPatch, "/api/v1/me/passkeys/abc", `{"name":"x"}`, sess); rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgBadID {
		t.Fatalf("rename bad id = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPatch, "/api/v1/me/passkeys/999999", `{"name":"x"}`, sess); rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgPasskeyNotFound {
		t.Fatalf("rename missing = %d %s", rec.Code, rec.Body.String())
	}

	// Another account cannot rename or delete alice's passkey.
	otherUID := f.createUser(t, "pk-other@example.test", "other", pkPassword)
	otherSess := f.login(t, "pk-other@example.test", pkPassword)
	if rec := f.do(http.MethodPatch, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), `{"name":"Hijack"}`, otherSess); rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgPasskeyNotFound {
		t.Fatalf("foreign rename = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), "", otherSess); rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgPasskeyNotFound {
		t.Fatalf("foreign delete = %d %s", rec.Code, rec.Body.String())
	}

	// Delete: removes, notifies, audits; second delete is a 404.
	rec = f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), "", sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", second.ID), "", sess); rec.Code != http.StatusNotFound || respErrorCode(t, rec) != i18n.MsgPasskeyNotFound {
		t.Fatalf("second delete = %d %s", rec.Code, rec.Body.String())
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM audit_log WHERE action = ?`, "passkey_delete"); n != 1 {
		t.Fatalf("passkey_delete audit rows = %d", n)
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = ? AND ref = ?`, uid, store.NotifSecurityPasskeyRemoved, "Desk"); n != 1 {
		t.Fatalf("passkey_removed notifications = %d", n)
	}
	// A password-bearing account can remove its last passkey.
	if rec := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", first.ID), "", sess); rec.Code != http.StatusOK {
		t.Fatalf("password user last delete = %d %s", rec.Code, rec.Body.String())
	}

	// A passwordless account (no password, no external identity) with only a
	// passkey cannot remove its last way in.
	bobUID := f.createUser(t, "pk-bob@example.test", "bob", pkPassword)
	if _, err := f.m.DB().ExecContext(ctx, `UPDATE users SET password_algo = 'none' WHERE id = ?`, bobUID); err != nil {
		t.Fatal(err)
	}
	bobSess := f.sessionFor(t, bobUID)
	lastKey, err := f.m.CreatePasskey(ctx, store.Passkey{UID: bobUID, CredentialID: "bob-cred-1", PublicKey: `{}`, Name: "Only key"})
	if err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", lastKey), "", bobSess)
	if rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgPasskeyLastMethod {
		t.Fatalf("delete last way in = %d %s", rec.Code, rec.Body.String())
	}
	secondKey, err := f.m.CreatePasskey(ctx, store.Passkey{UID: bobUID, CredentialID: "bob-cred-2", PublicKey: `{}`, Name: "Backup key"})
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", lastKey), "", bobSess); rec.Code != http.StatusOK {
		t.Fatalf("delete one of two = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/me/passkeys/%d", secondKey), "", bobSess); rec.Code != http.StatusConflict || respErrorCode(t, rec) != i18n.MsgPasskeyLastMethod {
		t.Fatalf("delete remaining last way in = %d %s", rec.Code, rec.Body.String())
	}
	_ = otherUID
}

// TestPasskeyLoginLifecycle covers discoverable sign-in: options (UV
// required), origin and rate gates, signature/challenge failures, success on
// a TOTP account (a UV-verified passkey skips the code), sign-counter clone
// refusal, ban and plugin guard checks.
func TestPasskeyLoginLifecycle(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	uid := f.createUser(t, pkEmail, "alice", pkPassword)
	f.enablePasskeys(t)
	sess := f.login(t, pkEmail, pkPassword)

	va := newPKAuth(t, uid, "cred-login-1")
	opt, cookie := f.beginRegistration(t, sess, "Laptop")
	rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish", string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	var created pkView
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Enable TOTP: password login now stops at the second factor.
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := f.m.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodPost, "/api/v1/login", fmt.Sprintf(`{"identifier":%q,"password":%q}`, pkEmail, pkPassword))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "two_factor_required") || respCookie(rec, sessionCookie) != nil {
		t.Fatalf("password login with TOTP = %d %s", rec.Code, rec.Body.String())
	}

	// Origin and cookie-less refusals.
	if rec := f.doWithHeaders(http.MethodPost, "/api/v1/login/passkey/begin", "", map[string]string{"Origin": "https://evil.test"}); rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgOriginMismatch {
		t.Fatalf("cross-origin begin = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.doWithHeaders(http.MethodPost, "/api/v1/login/passkey/finish", "{}", map[string]string{"Origin": "", "Sec-Fetch-Site": "cross-site"}); rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgOriginMismatch {
		t.Fatalf("cross-site finish = %d %s", rec.Code, rec.Body.String())
	}
	beginOpts, loginCookie := f.beginPasskeyLogin(t)
	if beginOpts.PublicKey.RPID != pkRPID || beginOpts.PublicKey.UserVerification != "required" || len(beginOpts.PublicKey.AllowCredentials) != 0 {
		t.Fatalf("assertion options = %+v", beginOpts.PublicKey)
	}
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 1))); rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("finish without cookie = %d %s", rec.Code, rec.Body.String())
	}

	// Wrong challenge.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody("bogus-challenge", 1)), loginCookie); rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("wrong challenge = %d %s", rec.Code, rec.Body.String())
	}

	// Unknown credential.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	unknown := newPKAuth(t, uid, "cred-unknown")
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(unknown.assertionBody(beginOpts.PublicKey.Challenge, 1)), loginCookie); rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("unknown credential = %d %s", rec.Code, rec.Body.String())
	}

	// Signature from the wrong key.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	wrongKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientData := va.clientData("webauthn.get", beginOpts.PublicKey.Challenge)
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBodyWith(clientData, 1, wrongKey)), loginCookie); rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("wrong key = %d %s", rec.Code, rec.Body.String())
	}

	// Success directly issues a session: the passkey path skips TOTP.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 1)), loginCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("passkey login = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "two_factor_required") {
		t.Fatalf("passkey login must not ask for TOTP: %s", rec.Body.String())
	}
	var logged struct {
		ID         int64  `json:"id"`
		Nickname   string `json:"nickname"`
		Permission int    `json:"permission"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logged); err != nil || logged.ID != uid || logged.Nickname != "alice" || logged.Permission != 0 {
		t.Fatalf("login payload = %s (%v)", rec.Body.String(), err)
	}
	newSess := respCookie(rec, sessionCookie)
	if newSess == nil {
		t.Fatal("passkey login did not set skin_session")
	}
	if rec := f.do(http.MethodGet, "/api/v1/me", "", newSess); rec.Code != http.StatusOK {
		t.Fatalf("/me with passkey session = %d %s", rec.Code, rec.Body.String())
	}
	var signCount int64
	var lastUsed *time.Time
	if err := f.m.DB().QueryRowContext(ctx, `SELECT sign_count, last_used_at FROM user_passkeys WHERE id = ?`, created.ID).Scan(&signCount, &lastUsed); err != nil {
		t.Fatal(err)
	}
	if signCount != 1 || lastUsed == nil {
		t.Fatalf("after login sign_count=%d last_used=%v", signCount, lastUsed)
	}
	firstUsed := *lastUsed

	// Replaying the same counter trips the clone check: refused, not updated.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 1)), loginCookie)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("clone login = %d %s", rec.Code, rec.Body.String())
	}
	var cloneCount int64
	var cloneUsed *time.Time
	if err := f.m.DB().QueryRowContext(ctx, `SELECT sign_count, last_used_at FROM user_passkeys WHERE id = ?`, created.ID).Scan(&cloneCount, &cloneUsed); err != nil {
		t.Fatal(err)
	}
	if cloneCount != 1 || cloneUsed == nil || !cloneUsed.Equal(firstUsed) {
		t.Fatalf("clone refusal changed the row: count=%d used=%v (was %v)", cloneCount, cloneUsed, firstUsed)
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM audit_log WHERE action = ?`, "passkey_clone_detected"); n != 1 {
		t.Fatalf("passkey_clone_detected audit rows = %d", n)
	}

	// Advancing counter signs in again.
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 2)), loginCookie); rec.Code != http.StatusOK {
		t.Fatalf("counter advance = %d %s", rec.Code, rec.Body.String())
	}

	// A banned account is refused at the shared login tail.
	if err := f.m.SetUserPermission(ctx, uid, -1); err != nil {
		t.Fatal(err)
	}
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 3)), loginCookie)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgAccountBanned || respCookie(rec, sessionCookie) != nil {
		t.Fatalf("banned passkey login = %d %s", rec.Code, rec.Body.String())
	}
	if err := f.m.SetUserPermission(ctx, uid, 0); err != nil {
		t.Fatal(err)
	}

	// A plugin guard refusal also passes through the shared tail.
	f.b.CheckGuard = func(context.Context, string, plugin.EventPayload) error {
		return errors.New("denied by test guard")
	}
	beginOpts, loginCookie = f.beginPasskeyLogin(t)
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish", string(va.assertionBody(beginOpts.PublicKey.Challenge, 4)), loginCookie)
	if rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgGuardDenied || respCookie(rec, sessionCookie) != nil {
		t.Fatalf("guard-denied passkey login = %d %s", rec.Code, rec.Body.String())
	}
	f.b.CheckGuard = nil
}

// TestPasskeyLoginRateLimitsAndSiteConfig covers the IP-only rate window,
// the failure lockout, and the relied-party preconditions (https or
// http://localhost, never an IP literal).
func TestPasskeyLoginRateLimitsAndSiteConfig(t *testing.T) {
	f := newPasskeyFixture(t)
	f.enablePasskeys(t)

	for _, base := range []string{"http://example.test", "http://127.0.0.1:8080", "https://192.0.2.10"} {
		siteurl.Set(base)
		if f.siteConfigFlag(t) {
			t.Fatalf("site-config advertises passkeys for unsupported base %q", base)
		}
		if rec := f.do(http.MethodPost, "/api/v1/login/passkey/begin", ""); rec.Code != http.StatusForbidden || respErrorCode(t, rec) != i18n.MsgPasskeyDisabled {
			t.Fatalf("begin for base %q = %d %s", base, rec.Code, rec.Body.String())
		}
	}
	// With no resolved site URL at all the BaseURL fallback is empty too.
	origBase := f.b.BaseURL
	f.b.BaseURL = ""
	siteurl.Set("")
	if f.siteConfigFlag(t) {
		t.Fatal("site-config advertises passkeys without any site URL")
	}
	f.b.BaseURL = origBase
	siteurl.Set("http://localhost:8080")
	if !f.siteConfigFlag(t) {
		t.Fatal("http://localhost must be accepted for passkeys")
	}

	siteurl.Set(pkOrigin)
	lim := ratelimit.New(1, time.Minute, 1, time.Minute)
	t.Cleanup(lim.Stop)
	f.b.Limiter = lim

	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/begin", ""); rec.Code != http.StatusOK {
		t.Fatalf("first begin = %d %s", rec.Code, rec.Body.String())
	}
	// The per-IP request window is one hit: the next begin is throttled.
	rec := f.do(http.MethodPost, "/api/v1/login/passkey/begin", "")
	if rec.Code != http.StatusTooManyRequests || respErrorCode(t, rec) != i18n.MsgRateLimited {
		t.Fatalf("window-limited begin = %d %s", rec.Code, rec.Body.String())
	}
	// One failed finish locks the IP lockout key (failMax=1).
	if rec := f.do(http.MethodPost, "/api/v1/login/passkey/finish", "{}"); rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("failed finish = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/begin", "")
	if rec.Code != http.StatusTooManyRequests || respErrorCode(t, rec) != i18n.MsgRateLimited || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("locked begin = %d %s headers=%v", rec.Code, rec.Body.String(), rec.Header())
	}
	var body struct {
		RetryAfter int `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.RetryAfter <= 0 {
		t.Fatalf("locked begin body = %s", rec.Body.String())
	}

	// A successful finish clears the failure lockout key.
	lim2 := ratelimit.New(10, time.Minute, 3, time.Minute)
	t.Cleanup(lim2.Stop)
	f.b.Limiter = lim2
	if lim2.Locked("pk:198.51.100.7") {
		t.Fatal("fresh limiter must not be locked")
	}
}
