package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/totp"
)

type testCodec struct{}

func (testCodec) SealString(s string) ([]byte, []byte, error) {
	ct := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		ct[i] = s[i] ^ 0x5a
	}
	return ct, []byte("nonce-12byte"), nil
}

func (testCodec) OpenString(ct, nonce []byte) (string, error) {
	if string(nonce) != "nonce-12byte" {
		return "", errors.New("bad nonce")
	}
	out := make([]byte, len(ct))
	for i := range ct {
		out[i] = ct[i] ^ 0x5a
	}
	return string(out), nil
}

func TestSQLiteTOTPLifecycleAndReplayGuard(t *testing.T) {
	st := openSQLiteStore(t)
	st.SetAccountSecrets(testCodec{})
	ctx := context.Background()
	uid, err := st.CreateUser(ctx, "totp@example.test", "Totpy", "hash", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if en, err := st.TOTPEnabled(ctx, uid); err != nil || en {
		t.Fatalf("fresh user enabled=%v err=%v", en, err)
	}
	// Stored secret must be ciphertext, never the base32 secret itself.
	secret := "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	if err := st.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatalf("CreatePendingTOTP: %v", err)
	}
	var stored string
	if err := st.DB().QueryRow(`SELECT secret_enc FROM user_totp WHERE uid = ?`, uid).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) {
		t.Fatalf("secret_enc holds plaintext: %q", stored)
	}
	if strings.Count(stored, ":") != 1 {
		t.Fatalf("secret_enc shape = %q, want base64:base64", stored)
	}
	if en, _ := st.TOTPEnabled(ctx, uid); en {
		t.Fatal("pending TOTP must not count as enabled")
	}
	now := time.Unix(1700000015, 0)
	code, _ := totp.CodeAt(secret, now)
	if ok, err := st.VerifyPendingTOTP(ctx, uid, "000000", now); err != nil || ok {
		t.Fatalf("wrong pending code: ok=%v err=%v", ok, err)
	}
	if ok, err := st.VerifyPendingTOTP(ctx, uid, code, now); err != nil || !ok {
		t.Fatalf("right pending code: ok=%v err=%v", ok, err)
	}
	// A second setup replaces the pending secret, but only while unconfirmed.
	secret2 := "KRSXG5CTMVRXEZLUKN2XAZLSKNSWG4TFOQ"
	if err := st.CreatePendingTOTP(ctx, uid, secret2); err != nil {
		t.Fatalf("replace pending: %v", err)
	}
	code2, _ := totp.CodeAt(secret2, now)
	if ok, _ := st.VerifyPendingTOTP(ctx, uid, code, now); ok {
		t.Fatal("old pending secret still verifies after replacement")
	}
	if ok, err := st.VerifyPendingTOTP(ctx, uid, code2, now); err != nil || !ok {
		t.Fatalf("new pending code: ok=%v err=%v", ok, err)
	}
	if err := st.EnableTOTP(ctx, uid, now); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	if en, err := st.TOTPEnabled(ctx, uid); err != nil || !en {
		t.Fatalf("after enable: enabled=%v err=%v", en, err)
	}
	if err := st.CreatePendingTOTP(ctx, uid, secret); !errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("pending after enable: err=%v, want ErrTOTPAlreadyEnabled", err)
	}
	if err := st.EnableTOTP(ctx, uid, now); !errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("second enable: err=%v, want ErrTOTPAlreadyEnabled", err)
	}
	if ok, err := st.VerifyTOTP(ctx, uid, code2, now); err != nil || !ok {
		t.Fatalf("first VerifyTOTP: ok=%v err=%v", ok, err)
	}
	// Same step again is a replay.
	if ok, err := st.VerifyTOTP(ctx, uid, code2, now); err != nil || ok {
		t.Fatalf("replayed step accepted: ok=%v err=%v", ok, err)
	}
	// Next step's code is accepted; the older step stays burned.
	nextCode, _ := totp.CodeAt(secret2, now.Add(30*time.Second))
	if ok, err := st.VerifyTOTP(ctx, uid, nextCode, now.Add(30*time.Second)); err != nil || !ok {
		t.Fatalf("next step: ok=%v err=%v", ok, err)
	}
	if ok, _ := st.VerifyTOTP(ctx, uid, code2, now); ok {
		t.Fatal("older step accepted after a newer step was used")
	}
	// Deleting rows: Disable reports the confirmed row and clears codes too.
	if err := st.ReplaceBackupCodes(ctx, uid, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	existed, err := st.DisableTOTP(ctx, uid)
	if err != nil || !existed {
		t.Fatalf("DisableTOTP: existed=%v err=%v", existed, err)
	}
	if en, _ := st.TOTPEnabled(ctx, uid); en {
		t.Fatal("still enabled after DisableTOTP")
	}
	if n, _ := st.CountBackupCodesLeft(ctx, uid); n != 0 {
		t.Fatalf("backup codes left after disable = %d", n)
	}
	if existed, _ := st.DisableTOTP(ctx, uid); existed {
		t.Fatal("second DisableTOTP reported an enabled row")
	}
	if ok, err := st.VerifyPendingTOTP(ctx, uid, code2, now); !errors.Is(err, ErrTOTPNotStarted) {
		t.Fatalf("verify pending without row: ok=%v err=%v", ok, err)
	}
}

func TestSQLiteTOTPRequiresCodec(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, _ := st.CreateUser(ctx, "nocodec@example.test", "NoCodec", "hash", 3, "")
	if err := st.CreatePendingTOTP(ctx, uid, "JBSWY3DPEHPK3PXP"); err == nil {
		t.Fatal("CreatePendingTOTP without a secret box must fail")
	}
}

func TestSQLiteBackupCodesSingleUseAndConcurrentConsume(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, _ := st.CreateUser(ctx, "codes@example.test", "Coder", "hash", 3, "")
	other, _ := st.CreateUser(ctx, "codes2@example.test", "Coder2", "hash", 3, "")
	hashes := []string{totp.HashBackupCode("aaaaabbbbb"), totp.HashBackupCode("cccccddddd"), totp.HashBackupCode("eeeeefffff")}
	if err := st.ReplaceBackupCodes(ctx, uid, hashes); err != nil {
		t.Fatal(err)
	}
	if n, err := st.CountBackupCodesLeft(ctx, uid); err != nil || n != 3 {
		t.Fatalf("count = %d err=%v", n, err)
	}
	// Another user's code set is independent.
	if ok, _ := st.ConsumeBackupCode(ctx, other, hashes[0]); ok {
		t.Fatal("another user consumed the code")
	}
	if ok, err := st.ConsumeBackupCode(ctx, uid, hashes[0]); err != nil || !ok {
		t.Fatalf("consume: ok=%v err=%v", ok, err)
	}
	if ok, _ := st.ConsumeBackupCode(ctx, uid, hashes[0]); ok {
		t.Fatal("backup code consumed twice")
	}
	if n, _ := st.CountBackupCodesLeft(ctx, uid); n != 2 {
		t.Fatalf("count after use = %d", n)
	}

	// Concurrent consumers race on one hash: exactly one must win.
	const racers = 8
	var wg sync.WaitGroup
	wins := make(chan bool, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := st.ConsumeBackupCode(ctx, uid, hashes[1])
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
		t.Fatalf("concurrent backup code consumers won=%d, want exactly 1", won)
	}

	// Replacing the set discards used and unused rows alike.
	if err := st.ReplaceBackupCodes(ctx, uid, []string{totp.HashBackupCode("fffffggggg")}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountBackupCodesLeft(ctx, uid); n != 1 {
		t.Fatalf("count after replace = %d", n)
	}
	if ok, _ := st.ConsumeBackupCode(ctx, uid, hashes[2]); ok {
		t.Fatal("old code still valid after replace")
	}
}

func TestSQLiteLoginChallengesSingleUseExpiryAndAttempts(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, _ := st.CreateUser(ctx, "chal@example.test", "Chally", "hash", 3, "")
	now := time.Now().UTC()
	h := func(s string) string { return fmt.Sprintf("%064s", s) }

	if err := st.CreateLoginChallenge(ctx, h("one"), uid, "login", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	c, ok, err := st.LoadLoginChallenge(ctx, h("one"), "login", now)
	if err != nil || !ok || c.UID != uid || c.Attempts != 0 {
		t.Fatalf("load live: %+v ok=%v err=%v", c, ok, err)
	}
	if _, ok, _ := st.LoadLoginChallenge(ctx, h("one"), "link", now); ok {
		t.Fatal("challenge accepted for a different purpose")
	}
	// The wrong-purpose read deleted the row.
	if _, ok, _ := st.LoadLoginChallenge(ctx, h("one"), "login", now); ok {
		t.Fatal("challenge survived a wrong-purpose load")
	}

	if err := st.CreateLoginChallenge(ctx, h("two"), uid, "login", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if good, err := st.ConsumeLoginChallenge(ctx, h("two")); err != nil || !good {
		t.Fatalf("consume: good=%v err=%v", good, err)
	}
	if good, _ := st.ConsumeLoginChallenge(ctx, h("two")); good {
		t.Fatal("challenge consumed twice")
	}

	// Five wrong codes burn the challenge.
	if err := st.CreateLoginChallenge(ctx, h("three"), uid, "login", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxChallengeAttempts-1; i++ {
		if err := st.BumpLoginChallenge(ctx, h("three")); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := st.LoadLoginChallenge(ctx, h("three"), "login", now); !ok {
			t.Fatalf("challenge died after %d attempts", i+1)
		}
	}
	if err := st.BumpLoginChallenge(ctx, h("three")); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.LoadLoginChallenge(ctx, h("three"), "login", now); ok {
		t.Fatal("challenge alive after 5 attempts")
	}

	// Expired rows do not load.
	if err := st.CreateLoginChallenge(ctx, h("four"), uid, "login", now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.LoadLoginChallenge(ctx, h("four"), "login", now); ok {
		t.Fatal("expired challenge loaded")
	}
}

func TestSQLiteSessionMetadataListAndRevoke(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, _ := st.CreateUser(ctx, "sess@example.test", "Session", "hash", 3, "")
	other, _ := st.CreateUser(ctx, "sess2@example.test", "Session2", "hash", 3, "")
	now := time.Now().UTC()
	exp := now.Add(24 * time.Hour)

	// Legacy CreateSession rows carry no metadata and count as never re-authed.
	if err := st.CreateSession(ctx, "legacy-token", uid, exp); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSessionMeta(ctx, "tok-a", uid, exp, "203.0.113.9", "UA-A/1.0"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSessionMeta(ctx, "tok-b", uid, exp, "198.51.100.7", strings.Repeat("U", 400)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSessionMeta(ctx, "tok-other", other, exp, "192.0.2.1", "Other"); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := st.SessionLastAuth(ctx, uid, "legacy-token"); err != nil || ok {
		t.Fatalf("legacy session last_auth: ok=%v err=%v", ok, err)
	}
	if ts, ok, err := st.SessionLastAuth(ctx, uid, "tok-a"); err != nil || !ok || now.Sub(ts) > time.Minute {
		t.Fatalf("tok-a last_auth: %v ok=%v err=%v", ts, ok, err)
	}

	list, err := st.ListUserSessions(ctx, uid, "tok-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("sessions = %d, want 3", len(list))
	}
	byIP := map[string]UserSession{}
	for _, s := range list {
		if len(s.ID) != 16 {
			t.Errorf("session id %q is not 16 chars", s.ID)
		}
		byIP[s.IP] = s
	}
	a := byIP["203.0.113.9"]
	if !a.Current || a.UserAgent != "UA-A/1.0" || a.LastAuthAt == nil {
		t.Errorf("tok-a row = %+v", a)
	}
	if b := byIP["198.51.100.7"]; b.Current || b.UserAgent == "" || len([]rune(b.UserAgent)) != 255 {
		t.Errorf("tok-b row = %+v (ua runes %d)", b, len([]rune(b.UserAgent)))
	}
	if l := byIP[""]; l.LastAuthAt != nil || l.Current {
		t.Errorf("legacy row = %+v", l)
	}
	if _, leaked := byIP["tok-a"]; leaked {
		t.Error("session ID must be a digest prefix, not the token")
	}

	// Revoke one by prefix: only the owner can, and only that session dies.
	prefixB := ""
	for _, s := range list {
		if s.IP == "198.51.100.7" {
			prefixB = s.ID
		}
	}
	if ok, err := st.RevokeSessionByPrefix(ctx, other, prefixB); err != nil || ok {
		t.Fatalf("foreign prefix revoke: ok=%v err=%v", ok, err)
	}
	if ok, err := st.RevokeSessionByPrefix(ctx, uid, prefixB); err != nil || !ok {
		t.Fatalf("prefix revoke: ok=%v err=%v", ok, err)
	}
	if ok, _ := st.RevokeSessionByPrefix(ctx, uid, prefixB); ok {
		t.Fatal("revoking the same prefix twice reported success")
	}

	// TouchLastAuth moves the freshness stamp.
	stamp := now.Add(-2 * time.Hour)
	if err := st.TouchLastAuth(ctx, uid, "tok-a", stamp); err != nil {
		t.Fatal(err)
	}
	if ts, ok, _ := st.SessionLastAuth(ctx, uid, "tok-a"); !ok || !ts.Equal(stamp) {
		t.Fatalf("after touch: %v ok=%v, want %v", ts, ok, stamp)
	}

	// Revoke-others keeps the caller's session and leaves other users alone.
	if err := st.CreateSessionMeta(ctx, "tok-c", uid, exp, "203.0.113.10", "UA-C"); err != nil {
		t.Fatal(err)
	}
	n, err := st.RevokeOtherSessions(ctx, uid, "tok-a")
	if err != nil || n != 2 { // tok-c and legacy-token
		t.Fatalf("revoke others: n=%d err=%v", n, err)
	}
	if _, err := st.SessionUser(ctx, "legacy-token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy-token survived revoke-others: err=%v", err)
	}
	if _, err := st.SessionUser(ctx, "tok-c"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tok-c survived revoke-others: err=%v", err)
	}
	if _, err := st.SessionUser(ctx, "tok-a"); err != nil {
		t.Fatalf("current session died: %v", err)
	}
	if _, err := st.SessionUser(ctx, "tok-other"); err != nil {
		t.Fatalf("other user's session died: %v", err)
	}
}

func TestSQLiteVerifyPasswordNoneAndPasswordUsable(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	uid, err := st.CreateUser(ctx, "nopass@example.test", "NoPass", "unused", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.PasswordUsable(ctx, uid); err != nil || !ok {
		t.Fatalf("normal password usable: ok=%v err=%v", ok, err)
	}
	if _, err := st.DB().Exec(`UPDATE users SET password_algo = 'none' WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.VerifyPassword(ctx, uid, ""); err != nil || ok {
		t.Fatalf("passwordless account verified a password: ok=%v err=%v", ok, err)
	}
	if ok, err := st.PasswordUsable(ctx, uid); err != nil || ok {
		t.Fatalf("none algo should not be usable: ok=%v err=%v", ok, err)
	}
}

func TestSQLiteAdminUsersReportsTOTPEnabled(t *testing.T) {
	st := openSQLiteStore(t)
	st.SetAccountSecrets(testCodec{})
	ctx := context.Background()
	with2FA, _ := st.CreateUser(ctx, "a2fa@example.test", "With2FA", "hash", 3, "")
	plain, _ := st.CreateUser(ctx, "bplain@example.test", "Plain", "hash", 3, "")
	secret := "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	now := time.Unix(1700000015, 0)
	if err := st.CreatePendingTOTP(ctx, with2FA, secret); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, with2FA, now); err != nil {
		t.Fatal(err)
	}
	rows, total, err := st.AdminUsers(ctx, "", 1, 50)
	if err != nil || total != 2 {
		t.Fatalf("AdminUsers: total=%d err=%v", total, err)
	}
	got := map[int64]int{}
	for _, r := range rows {
		got[r["id"].(int64)] = r["totpEnabled"].(int)
	}
	if got[with2FA] != 1 || got[plain] != 0 {
		t.Fatalf("totpEnabled flags = %v", got)
	}
}
