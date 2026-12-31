package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPasskeyCRUDAndCeremony(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, err := st.CreateUser(ctx, "pk@example.test", "pk-user", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateUser(ctx, "other-pk@example.test", "pk-other", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}

	id, err := st.CreatePasskey(ctx, Passkey{
		UID: uid, CredentialID: "cred-one", PublicKey: `{"id":"Y3JlZC1vbmU"}`,
		SignCount: 3, AAGUID: "00000000-0000-0000-0000-000000000000", Name: "Laptop",
		Transports: "internal,hybrid", BackupEligible: true, BackupState: false,
	})
	if err != nil || id <= 0 {
		t.Fatalf("CreatePasskey = %d, %v", id, err)
	}
	if _, err := st.CreatePasskey(ctx, Passkey{UID: other, CredentialID: "cred-one", PublicKey: `{}`, Name: "Dup"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate credential_id err = %v, want ErrDuplicate", err)
	}
	got, ok, err := st.PasskeyByCredentialID(ctx, "cred-one")
	if err != nil || !ok || got.ID != id || got.UID != uid || got.Name != "Laptop" ||
		got.SignCount != 3 || !got.BackupEligible || got.BackupState || got.Transports != "internal,hybrid" ||
		got.AAGUID != "00000000-0000-0000-0000-000000000000" || got.LastUsedAt != nil {
		t.Fatalf("PasskeyByCredentialID = %+v ok=%v err=%v", got, ok, err)
	}
	if _, ok, err := st.PasskeyByCredentialID(ctx, "missing"); err != nil || ok {
		t.Fatalf("missing credential: ok=%v err=%v", ok, err)
	}

	if _, err := st.CreatePasskey(ctx, Passkey{UID: uid, CredentialID: "cred-two", PublicKey: `{}`, Name: "Phone"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.PasskeysByUser(ctx, uid)
	if err != nil || len(list) != 2 || list[0].CredentialID != "cred-one" || list[1].CredentialID != "cred-two" {
		t.Fatalf("PasskeysByUser = %+v err=%v", list, err)
	}
	if n, err := st.CountPasskeys(ctx, uid); err != nil || n != 2 {
		t.Fatalf("CountPasskeys = %d err=%v", n, err)
	}

	// Rename: ownership enforced; renaming to the same value is not a 404.
	if err := st.RenamePasskey(ctx, uid, id, "Work laptop"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := st.RenamePasskey(ctx, uid, id, "Work laptop"); err != nil {
		t.Fatalf("rename to same name: %v", err)
	}
	if err := st.RenamePasskey(ctx, other, id, "Hijack"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign rename err = %v, want ErrNotFound", err)
	}

	// Login bookkeeping persists the counter, backup state, refreshed record and last-used time.
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpdatePasskeyAfterLogin(ctx, id, 9, true, `{"id":"Y3JlZC1vbmU","updated":true}`, now); err != nil {
		t.Fatalf("UpdatePasskeyAfterLogin: %v", err)
	}
	got, _, _ = st.PasskeyByCredentialID(ctx, "cred-one")
	if got.SignCount != 9 || !got.BackupState || got.PublicKey != `{"id":"Y3JlZC1vbmU","updated":true}` ||
		got.LastUsedAt == nil || !got.LastUsedAt.Equal(now) {
		t.Fatalf("after login = %+v", got)
	}
	if err := st.UpdatePasskeyAfterLogin(ctx, 999999, 1, false, `{}`, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdatePasskeyAfterLogin(missing) err = %v, want ErrNotFound", err)
	}

	// Ceremonies: kind must match, a row is single-use, expired rows are rejected and removed.
	hash := strings.Repeat("a", 64)
	if err := st.CreatePasskeyCeremony(ctx, hash, uid, "register", `{"name":"x"}`, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ConsumePasskeyCeremony(ctx, hash, "login", now); err != nil || ok {
		t.Fatalf("wrong-kind consume: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.ConsumePasskeyCeremony(ctx, hash, "register", now); err != nil || ok {
		t.Fatalf("consumed row must not be reusable: ok=%v err=%v", ok, err)
	}
	if err := st.CreatePasskeyCeremony(ctx, hash, uid, "register", `{"name":"x"}`, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	cer, ok, err := st.ConsumePasskeyCeremony(ctx, hash, "register", now)
	if err != nil || !ok || cer.UID != uid || cer.Kind != "register" || cer.Session != `{"name":"x"}` {
		t.Fatalf("consume = %+v ok=%v err=%v", cer, ok, err)
	}
	if _, ok, _ := st.ConsumePasskeyCeremony(ctx, hash, "register", now); ok {
		t.Fatal("ceremony consumed twice")
	}

	expired := strings.Repeat("b", 64)
	if err := st.CreatePasskeyCeremony(ctx, expired, uid, "login", `{}`, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.ConsumePasskeyCeremony(ctx, expired, "login", now); ok {
		t.Fatal("expired ceremony accepted")
	}
	var left int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM passkey_ceremonies WHERE token_hash = ?`, expired).Scan(&left); err != nil || left != 0 {
		t.Fatalf("expired ceremony not deleted: left=%d err=%v", left, err)
	}

	// Purge removes rows past expiry and leaves live ones.
	live := strings.Repeat("c", 64)
	old := strings.Repeat("d", 64)
	if err := st.CreatePasskeyCeremony(ctx, live, 0, "login", `{}`, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePasskeyCeremony(ctx, old, 0, "login", `{}`, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _ = st.DB().ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE token_hash = ?`, old); err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePasskeyCeremony(ctx, old, 0, "login", `{}`, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, err := st.PurgeExpiredPasskeyCeremonies(ctx); err != nil || n != 1 {
		t.Fatalf("PurgeExpiredPasskeyCeremonies = %d err=%v, want 1", n, err)
	}
	if _, ok, _ := st.ConsumePasskeyCeremony(ctx, live, "login", now); !ok {
		t.Fatal("live ceremony was purged")
	}

	// Concurrent consumers on one hash: exactly one wins.
	race := strings.Repeat("e", 64)
	if err := st.CreatePasskeyCeremony(ctx, race, 0, "login", `{}`, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	const racers = 8
	var wg sync.WaitGroup
	wins := make(chan bool, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := st.ConsumePasskeyCeremony(ctx, race, "login", now)
			if err != nil {
				t.Errorf("concurrent consume: %v", err)
			}
			wins <- ok
		}()
	}
	wg.Wait()
	close(wins)
	won := 0
	for ok := range wins {
		if ok {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("concurrent ceremony consumers won=%d, want exactly 1", won)
	}
}

func TestPasskeyLastLoginMethodGuard(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, identID, err := st.CreateExternalUserWithIdentity(ctx, "pwless@example.test", "pwless", 3, "",
		ExternalIdentity{Plugin: "sso", Provider: "acme", Subject: "sub-pk"})
	if err != nil {
		t.Fatal(err)
	}
	// A passwordless account with only an external identity can drop that
	// identity only while another way in exists.
	passkeyID, err := st.CreatePasskey(ctx, Passkey{UID: uid, CredentialID: "pwless-cred", PublicKey: `{}`, Name: "Key"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteExternalIdentity(ctx, uid, identID); err != nil {
		t.Fatalf("unlink external while a passkey remains: %v", err)
	}
	if err := st.DeletePasskey(ctx, uid, passkeyID); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("deleting the only way in: err = %v, want ErrLastLoginMethod", err)
	}
	if n, _ := st.CountPasskeys(ctx, uid); n != 1 {
		t.Fatalf("refused delete still removed the row: count=%d", n)
	}

	// With two passkeys either can go, but the last one still cannot.
	secondID, err := st.CreatePasskey(ctx, Passkey{UID: uid, CredentialID: "pwless-cred-2", PublicKey: `{}`, Name: "Key 2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, uid, passkeyID); err != nil {
		t.Fatalf("delete one of two passkeys: %v", err)
	}
	if err := st.DeletePasskey(ctx, uid, secondID); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("last passkey delete: err = %v, want ErrLastLoginMethod", err)
	}

	// A fresh external identity also makes the last passkey removable.
	newIdent, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: uid, Plugin: "sso", Provider: "acme", Subject: "sub-pk-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, uid, secondID); err != nil {
		t.Fatalf("delete last passkey while an identity remains: %v", err)
	}
	// And now the external guard counts passkeys: none left, so the identity is the last way.
	if err := st.DeleteExternalIdentity(ctx, uid, newIdent); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("unlink last identity with no passkey: err = %v, want ErrLastLoginMethod", err)
	}

	// A password-bearing account can always delete its last passkey.
	pwUser, err := st.CreateUser(ctx, "pw-pk@example.test", "pw-pk", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	pwKey, err := st.CreatePasskey(ctx, Passkey{UID: pwUser, CredentialID: "pw-user-cred", PublicKey: `{}`, Name: "Key"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, pwUser, pwKey); err != nil {
		t.Fatalf("password user deleting last passkey: %v", err)
	}

	// Ownership: another user's id is simply not found.
	own, err := st.CreatePasskey(ctx, Passkey{UID: pwUser, CredentialID: "owner-cred", PublicKey: `{}`, Name: "Key"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, uid, own); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete err = %v, want ErrNotFound", err)
	}
}

func TestPasskeyOperatorResetAndUserDelete(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, err := st.CreateUser(ctx, "reset-pk@example.test", "reset-pk", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, cid := range []string{"reset-a", "reset-b"} {
		if _, err := st.CreatePasskey(ctx, Passkey{UID: uid, CredentialID: cid, PublicKey: `{}`, Name: cid}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CreatePasskeyCeremony(ctx, strings.Repeat("f", 64), uid, "register", `{}`, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	n, err := st.DeletePasskeysByUser(ctx, uid)
	if err != nil || n != 2 {
		t.Fatalf("DeletePasskeysByUser = %d err=%v, want 2", n, err)
	}
	if left, _ := st.CountPasskeys(ctx, uid); left != 0 {
		t.Fatalf("passkeys left after reset = %d", left)
	}
	var ceremonies int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM passkey_ceremonies WHERE uid = ?`, uid).Scan(&ceremonies); err != nil || ceremonies != 0 {
		t.Fatalf("ceremonies left after reset = %d err=%v", ceremonies, err)
	}
	if n, err := st.DeletePasskeysByUser(ctx, uid); err != nil || n != 0 {
		t.Fatalf("second reset = %d err=%v, want 0", n, err)
	}

	// AdminUsers exposes the count per row.
	if _, err := st.CreatePasskey(ctx, Passkey{UID: uid, CredentialID: "reset-c", PublicKey: `{}`, Name: "c"}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.AdminUsers(ctx, "reset-pk", 1, 50)
	if err != nil || len(rows) != 1 || rows[0]["passkeyCount"] != 1 {
		t.Fatalf("AdminUsers passkeyCount = %+v err=%v", rows, err)
	}

	// Deleting the user removes credentials and ceremonies too.
	if err := st.CreatePasskeyCeremony(ctx, strings.Repeat("9", 64), uid, "register", `{}`, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, uid); err != nil {
		t.Fatal(err)
	}
	var pkLeft, cerLeft int
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM user_passkeys WHERE uid = ?`, uid).Scan(&pkLeft)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM passkey_ceremonies WHERE uid = ?`, uid).Scan(&cerLeft)
	if pkLeft != 0 || cerLeft != 0 {
		t.Fatalf("DeleteUser left passkeys=%d ceremonies=%d", pkLeft, cerLeft)
	}
}
