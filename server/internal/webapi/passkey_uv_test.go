package webapi

// Regression tests for audit #6: passkey ceremonies must require user
// verification (UV). A credential assertion carrying only User Present must
// never be accepted as a substitute for TOTP, and registration without UV must
// not enrol a credential.

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/totp"
)

// registrationBodyWithoutUV is the standard virtual-authenticator
// attestation with the UV flag cleared (UP + attested credential data only).
func registrationBodyWithoutUV(a *pkAuth, challenge string) []byte {
	clientData := a.clientData("webauthn.create", challenge)
	flags := protocol.FlagUserPresent | protocol.FlagAttestedCredentialData
	authData := a.authData(flags, 0, a.attestedCredentialData())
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
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return body
}

// assertionBodyWithoutUV signs a valid assertion whose authenticator flags
// carry User Present only (UV bit cleared).
func assertionBodyWithoutUV(a *pkAuth, challenge string, counter uint32) []byte {
	clientData := a.clientData("webauthn.get", challenge)
	authData := a.authData(protocol.FlagUserPresent, counter, nil)
	clientDataHash := sha256.Sum256(clientData)
	signed := make([]byte, 0, len(authData)+len(clientDataHash))
	signed = append(signed, authData...)
	signed = append(signed, clientDataHash[:]...)
	digest := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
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

func TestPasskeyCeremoniesRequireUserVerification(t *testing.T) {
	f := newPasskeyFixture(t)
	const email = "uv-required@example.test"
	uid := f.createUser(t, email, "uvrequired", pkPassword)
	f.enablePasskeys(t)
	sess := f.login(t, email, pkPassword)
	va := newPKAuth(t, uid, "cred-uv-required-1")

	// Registration options must ask the authenticator for UV.
	opt, cookie := f.beginRegistration(t, sess, "Laptop")
	if got := opt.PublicKey.AuthenticatorSelection.UserVerification; got != "required" {
		t.Fatalf("registration userVerification=%q, want required", got)
	}
	rec := f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish",
		string(registrationBodyWithoutUV(va, opt.PublicKey.Challenge)), sess, cookie)
	if rec.Code != http.StatusBadRequest || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("UV-less registration = %d %s, want 400 %s", rec.Code, rec.Body.String(), i18n.MsgPasskeyVerifyFailed)
	}
	if n := f.countRows(t, `SELECT COUNT(*) FROM user_passkeys WHERE uid = ?`, uid); n != 0 {
		t.Fatalf("UV-less registration stored %d credential(s), want 0", n)
	}

	// A UV-verified registration still succeeds and is stored.
	opt, cookie = f.beginRegistration(t, sess, "Laptop")
	rec = f.do(http.MethodPost, "/api/v1/me/passkeys/register/finish",
		string(va.registrationBody(opt.PublicKey.Challenge)), sess, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("UV registration = %d %s", rec.Code, rec.Body.String())
	}

	// With TOTP enabled the password path stops at the second factor and the
	// passkey ceremony must require UV.
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.CreatePendingTOTP(t.Context(), uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := f.m.EnableTOTP(t.Context(), uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodPost, "/api/v1/login", fmt.Sprintf(`{"identifier":%q,"password":%q}`, email, pkPassword))
	if rec.Code != http.StatusOK || respCookie(rec, sessionCookie) != nil {
		t.Fatalf("password login with TOTP = %d %s", rec.Code, rec.Body.String())
	}
	opts, loginCookie := f.beginPasskeyLogin(t)
	if got := opts.PublicKey.UserVerification; got != "required" {
		t.Fatalf("assertion userVerification=%q, want required", got)
	}

	// A valid signature with UV cleared must not issue a session.
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish",
		string(assertionBodyWithoutUV(va, opts.PublicKey.Challenge, 1)), loginCookie)
	if rec.Code != http.StatusUnauthorized || respErrorCode(t, rec) != i18n.MsgPasskeyVerifyFailed {
		t.Fatalf("UV-less assertion = %d %s, want 401 %s", rec.Code, rec.Body.String(), i18n.MsgPasskeyVerifyFailed)
	}
	if respCookie(rec, sessionCookie) != nil {
		t.Fatal("UV-less assertion issued a session cookie")
	}

	// The rejected assertion must not advance the sign counter, so a genuine
	// UV-verified assertion with the same counter is accepted next.
	opts, loginCookie = f.beginPasskeyLogin(t)
	rec = f.do(http.MethodPost, "/api/v1/login/passkey/finish",
		string(va.assertionBody(opts.PublicKey.Challenge, 1)), loginCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("UV-verified assertion after refusal = %d %s", rec.Code, rec.Body.String())
	}
	if respCookie(rec, sessionCookie) == nil {
		t.Fatal("UV-verified assertion did not issue a session")
	}
}
