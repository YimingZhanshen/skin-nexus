package ygg

// Validate answers "may this token play?". It has to agree with Join when the
// email-verification gate is on: a token issued before the gate was enabled,
// or inside the grace window, must not keep reporting 204 after the account
// became pending.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func validateRec(t *testing.T, api *API, accessToken string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, api.Handler(), "POST", "/api/yggdrasil/authserver/validate",
		`{"accessToken":"`+accessToken+`","clientToken":"ct"}`, nil)
}

func TestValidateHonoursEmailVerificationGate(t *testing.T) {
	api, st := newTestAPI(t)
	access := authenticateSteve(t, api)
	fixed := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	api.svc.now = func() time.Time { return fixed }

	// Gate off: unchanged 204.
	if rec := validateRec(t, api, access); rec.Code != http.StatusNoContent {
		t.Fatalf("validate gate off = %d %s, want 204", rec.Code, rec.Body.String())
	}

	api.svc.RequireVerification = true
	setUnverified(st, fixed.Add(-36*time.Hour))

	rec := validateRec(t, api, access)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("validate unverified = %d %s, want 403", rec.Code, rec.Body.String())
	}
	var body struct {
		Error        string `json:"error"`
		ErrorMessage string `json:"errorMessage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "ForbiddenOperationException" || body.ErrorMessage != "Invalid token." {
		t.Fatalf("validate unverified body = %q", rec.Body.String())
	}

	// Join and validate must agree on the same token.
	j := joinWith(t, api, access, "g-validate")
	if j.Code != http.StatusForbidden || !strings.Contains(j.Body.String(), "Email not verified") {
		t.Fatalf("join unverified = %d %s, want 403 Email not verified", j.Code, j.Body.String())
	}

	// Verifying the address re-enables both surfaces without re-login.
	u := st.byID[1]
	u.EmailVerified = true
	st.byID[1] = u
	st.users["steve"] = u
	if rec := validateRec(t, api, access); rec.Code != http.StatusNoContent {
		t.Fatalf("validate verified = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if j := joinWith(t, api, access, "g-validate-ok"); j.Code != http.StatusNoContent {
		t.Fatalf("join verified = %d %s, want 204", j.Code, j.Body.String())
	}
}

// Inside the grace window the same pending account still validates (204) and
// joins: the gate decision is the shared verifygate rule, not a second copy.
func TestValidateHonoursEmailVerificationGrace(t *testing.T) {
	api, st := newTestAPI(t)
	access := authenticateSteve(t, api)
	fixed := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	api.svc.now = func() time.Time { return fixed }
	api.svc.RequireVerification = true
	api.svc.VerifyGrace = 72 * time.Hour
	setUnverified(st, fixed.Add(-36*time.Hour))

	if rec := validateRec(t, api, access); rec.Code != http.StatusNoContent {
		t.Fatalf("validate inside grace = %d %s, want 204", rec.Code, rec.Body.String())
	}
}
