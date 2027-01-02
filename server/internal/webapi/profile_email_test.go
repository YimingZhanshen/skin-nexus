package webapi

// Regression test for audit #7: saving the profile must not un-verify an
// already verified mailbox unless the address actually changes.

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

func TestProfileUpdateKeepsEmailVerifiedForUnchangedAddress(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	const email = "verified-profile@example.test"
	uid := f.createUser(t, email, "verifiedprofile", pkPassword)
	if err := f.m.SetEmailVerified(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	sess := f.login(t, email, pkPassword)
	read := func() int {
		var v int
		if err := f.m.DB().QueryRowContext(ctx, `SELECT email_verified FROM users WHERE id = ?`, uid).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := read(); got != 1 {
		t.Fatalf("precondition email_verified=%d, want 1", got)
	}

	// Nickname-only edit.
	rec := f.do(http.MethodPut, "/api/v1/me/profile", `{"nickname":"verifiednew"}`, sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("nickname update = %d %s", rec.Code, rec.Body.String())
	}
	if got := read(); got != 1 {
		t.Fatalf("nickname-only update cleared email_verified (now %d)", got)
	}

	// Re-submitting the current address, alone and alongside a nickname.
	for _, body := range []string{
		fmt.Sprintf(`{"email":%q}`, email),
		fmt.Sprintf(`{"nickname":"verifiedagain","email":%q}`, email),
	} {
		rec = f.do(http.MethodPut, "/api/v1/me/profile", body, sess)
		if rec.Code != http.StatusOK {
			t.Fatalf("same-email update %s = %d %s", body, rec.Code, rec.Body.String())
		}
		if got := read(); got != 1 {
			t.Fatalf("re-submitting the same address %s cleared email_verified (now %d)", body, got)
		}
	}

	// A genuinely new address must be unverified.
	const newEmail = "verified-profile-new@example.test"
	rec = f.do(http.MethodPut, "/api/v1/me/profile", fmt.Sprintf(`{"email":%q}`, newEmail), sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("new-email update = %d %s", rec.Code, rec.Body.String())
	}
	if got := read(); got != 0 {
		t.Fatalf("new address left email_verified=%d, want 0", got)
	}
}
