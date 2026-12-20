package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSQLiteExternalStateSingleUseExpiryAndConcurrency(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Without the account secret box a state row cannot be stored.
	if err := st.CreateExternalState(ctx, strings.Repeat("a", 64), "sso", "acme", "login", 0, "ver", "", now.Add(time.Minute)); err == nil {
		t.Fatal("CreateExternalState succeeded without a secret codec")
	}
	st.SetAccountSecrets(testCodec{})

	hash := strings.Repeat("b", 64)
	if err := st.CreateExternalState(ctx, hash, "sso", "acme", "login", 42, "verifier-xyz", "/user/closet", now.Add(10*time.Minute)); err != nil {
		t.Fatalf("create state: %v", err)
	}
	var stored string
	if err := st.DB().QueryRow(`SELECT verifier_enc FROM external_login_states WHERE state_hash = ?`, hash).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "verifier-xyz") {
		t.Fatalf("verifier stored in plaintext: %q", stored)
	}
	got, ok, err := st.ConsumeExternalState(ctx, hash, now)
	if err != nil || !ok {
		t.Fatalf("consume: ok=%v err=%v", ok, err)
	}
	if got.Plugin != "sso" || got.Provider != "acme" || got.Intent != "login" || got.UID != 42 ||
		got.Verifier != "verifier-xyz" || got.NextPath != "/user/closet" {
		t.Fatalf("state = %+v", got)
	}
	if _, ok, _ := st.ConsumeExternalState(ctx, hash, now); ok {
		t.Fatal("state consumed twice")
	}

	// Expired rows are rejected and deleted.
	expired := strings.Repeat("c", 64)
	if err := st.CreateExternalState(ctx, expired, "sso", "acme", "link", 1, "v", "", now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.ConsumeExternalState(ctx, expired, now); ok {
		t.Fatal("expired state accepted")
	}
	var left int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM external_login_states WHERE state_hash = ?`, expired).Scan(&left); err != nil || left != 0 {
		t.Fatalf("expired row not deleted: left=%d err=%v", left, err)
	}

	// Concurrent consumers on one hash: exactly one wins.
	race := strings.Repeat("d", 64)
	if err := st.CreateExternalState(ctx, race, "sso", "acme", "login", 0, "v", "", now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	const racers = 8
	var wg sync.WaitGroup
	wins := make(chan bool, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := st.ConsumeExternalState(ctx, race, now)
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
		t.Fatalf("concurrent state consumers won=%d, want exactly 1", won)
	}
}

func TestSQLiteExternalIdentitiesLifecycle(t *testing.T) {
	st := openSQLiteStore(t)
	st.SetAccountSecrets(testCodec{})
	ctx := context.Background()
	now := time.Now().UTC()

	// Passwordless user + first identity are created atomically.
	uid, identID, err := st.CreateExternalUserWithIdentity(ctx, "sso@example.test", "ExtUser", 3, "203.0.113.5",
		ExternalIdentity{Plugin: "sso", Provider: "acme", Subject: "sub-1", Email: "sso@example.test", EmailVerified: true, DisplayName: "Ext User"})
	if err != nil || uid == 0 || identID == 0 {
		t.Fatalf("create external user = %d/%d %v", uid, identID, err)
	}
	if ok, err := st.PasswordUsable(ctx, uid); err != nil || ok {
		t.Fatalf("external user password usable=%v err=%v", ok, err)
	}
	var algo, dbEmail string
	var ev int
	if err := st.DB().QueryRow(`SELECT password_algo, email_verified, email FROM users WHERE id = ?`, uid).Scan(&algo, &ev, &dbEmail); err != nil {
		t.Fatal(err)
	}
	if algo != "none" || ev != 1 || dbEmail != "sso@example.test" {
		t.Fatalf("users row = algo=%q verified=%d email=%q", algo, ev, dbEmail)
	}
	if n, err := st.CountUsersByIP(ctx, "203.0.113.5"); err != nil || n != 1 {
		t.Fatalf("ip count = %d err=%v", n, err)
	}

	// Duplicate subject / duplicate email / duplicate nickname are refused.
	if _, _, err := st.CreateExternalUserWithIdentity(ctx, "other@example.test", "OtherUser", 3, "",
		ExternalIdentity{Plugin: "sso", Provider: "acme", Subject: "sub-1"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate subject err = %v", err)
	}
	if _, _, err := st.CreateExternalUserWithIdentity(ctx, "sso@example.test", "ThirdUser", 3, "",
		ExternalIdentity{Plugin: "sso", Provider: "acme", Subject: "sub-2"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate email err = %v", err)
	}
	if n, _ := st.CountUsers(ctx); n != 1 {
		t.Fatalf("rolled-back duplicates left users: %d", n)
	}

	e, ok, err := st.ExternalIdentityBySubject(ctx, "sso", "acme", "sub-1")
	if err != nil || !ok || e.UID != uid || e.ID != identID || !e.EmailVerified || e.DisplayName != "Ext User" || e.LastLoginAt != nil {
		t.Fatalf("by subject = %+v ok=%v err=%v", e, ok, err)
	}
	if _, ok, _ := st.ExternalIdentityBySubject(ctx, "sso", "acme", "nope"); ok {
		t.Fatal("unknown subject found")
	}

	// A password account can hold multiple bindings.
	pwUID, _ := st.CreateUser(ctx, "pw@example.test", "PwUser", "hash", 3, "")
	id1, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: pwUID, Plugin: "sso", Provider: "acme", Subject: "pw-sub-1", Email: "pw@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: pwUID, Plugin: "sso", Provider: "acme", Subject: "pw-sub-1"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate insert err = %v", err)
	}
	id2, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: pwUID, Plugin: "other", Provider: "beta", Subject: "pw-sub-2"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := st.IdentitiesByUser(ctx, pwUID)
	if err != nil || len(list) != 2 || list[0].ID != id1 || list[1].ID != id2 {
		t.Fatalf("identities = %+v err=%v", list, err)
	}
	if n, err := st.CountIdentitiesByUser(ctx, pwUID); err != nil || n != 2 {
		t.Fatalf("count = %d err=%v", n, err)
	}

	// Touch records the last login.
	if err := st.TouchExternalLogin(ctx, id1, now); err != nil {
		t.Fatal(err)
	}
	e, _, _ = st.ExternalIdentityBySubject(ctx, "sso", "acme", "pw-sub-1")
	if e.LastLoginAt == nil || e.LastLoginAt.Sub(now).Abs() > time.Second {
		t.Fatalf("last login = %v (want ~%v)", e.LastLoginAt, now)
	}
	if err := st.TouchExternalLogin(ctx, 999999, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("touch missing err = %v", err)
	}

	// Ownership and last-method guards.
	if err := st.DeleteExternalIdentity(ctx, uid, id1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete other user's binding err = %v", err)
	}
	if err := st.DeleteExternalIdentity(ctx, uid, identID); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("delete last method err = %v", err)
	}
	second, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: uid, Plugin: "sso", Provider: "acme", Subject: "sub-1-b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteExternalIdentity(ctx, uid, identID); err != nil {
		t.Fatalf("delete with sibling binding: %v", err)
	}
	if err := st.DeleteExternalIdentity(ctx, uid, second); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("delete final binding err = %v", err)
	}
	if err := st.SetPasswordHash(ctx, uid, "new-hash"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteExternalIdentity(ctx, uid, second); err != nil {
		t.Fatalf("delete after setting password: %v", err)
	}
	if err := st.DeleteExternalIdentity(ctx, pwUID, id1); err != nil {
		t.Fatalf("delete password user's binding: %v", err)
	}
}

func TestSQLiteExternalLoginPurgeAndCascade(t *testing.T) {
	st := openSQLiteStore(t)
	st.SetAccountSecrets(testCodec{})
	ctx := context.Background()
	now := time.Now().UTC()

	uid, _, err := st.CreateExternalUserWithIdentity(ctx, "purge@example.test", "PurgeUser", 3, "",
		ExternalIdentity{Plugin: "sso", Provider: "acme", Subject: "purge-sub"})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := st.CreateUser(ctx, "keep@example.test", "KeepUser", "hash", 3, "")
	if _, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: other, Plugin: "other", Provider: "beta", Subject: "keep-sub"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateExternalState(ctx, strings.Repeat("e", 64), "sso", "acme", "login", 0, "v1", "", now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateExternalState(ctx, strings.Repeat("f", 64), "other", "beta", "login", 0, "v2", "", now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateExternalState(ctx, strings.Repeat("1", 64), "sso", "acme", "login", uid, "v3", "", now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	// Janitor sweep drops only expired states.
	if n, err := st.PurgeExpiredExternalLoginStates(ctx); err != nil || n != 1 {
		t.Fatalf("purge expired states = %d err=%v", n, err)
	}
	// Login challenges: expired >1h goes, fresher expired rows stay. Inserted
	// raw so CreateLoginChallenge's own write-time sweep does not eat them.
	for hash, exp := range map[string]time.Time{
		strings.Repeat("2", 64): now.Add(-2 * time.Hour),
		strings.Repeat("3", 64): now.Add(-10 * time.Minute),
		strings.Repeat("4", 64): now.Add(time.Hour),
	} {
		if _, err := st.DB().Exec(
			`INSERT INTO login_challenges (token_hash, uid, purpose, attempts, expires_at, created_at) VALUES (?,?,?,0,?,?)`,
			hash, other, "login", exp, now); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.PurgeExpiredLoginChallenges(ctx); err != nil || n != 1 {
		t.Fatalf("purge login challenges = %d err=%v", n, err)
	}

	// Plugin uninstall purge removes only that plugin's rows, with counts.
	ids, states, err := st.DeleteExternalLoginByPlugin(ctx, "sso")
	if err != nil || ids != 1 || states != 1 {
		t.Fatalf("plugin purge = ids:%d states:%d err=%v", ids, states, err)
	}
	if left, _ := st.CountIdentitiesByUser(ctx, uid); left != 0 {
		t.Fatalf("sso identities left: %d", left)
	}
	if left, _ := st.CountIdentitiesByUser(ctx, other); left != 1 {
		t.Fatalf("other plugin identity removed: %d", left)
	}
	if _, ok, _ := st.ConsumeExternalState(ctx, strings.Repeat("f", 64), now); !ok {
		t.Fatal("other plugin state removed")
	}

	// DeleteUser cascades through external identities and states.
	if _, err := st.InsertExternalIdentity(ctx, ExternalIdentity{UID: uid, Plugin: "other", Provider: "beta", Subject: "cascade-sub"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateExternalState(ctx, strings.Repeat("5", 64), "other", "beta", "link", uid, "v", "", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, uid); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM external_identities WHERE uid = ?`, uid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("identities after DeleteUser = %d err=%v", n, err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM external_login_states WHERE uid = ?`, uid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("states after DeleteUser = %d err=%v", n, err)
	}
}
