package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/totp"
	"skin-nexus/server/internal/ygg"
)

// cliFixture builds a throwaway SQLite site (fully migrated) and points the
// SKIN_* environment at it, so config.Load inside the commands reads it.
func cliFixture(t *testing.T) (*store.Mysql, string) {
	t.Helper()
	root := t.TempDir()
	dsn := "sqlite:" + filepath.Join(root, "site.db")
	migDir, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dsn, nil)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := migrate.ApplySQLDirTracked(st.DB(), migDir, st.Engine()); err != nil {
		_ = st.Close()
		t.Fatalf("apply migrations: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t.Setenv("SKIN_DATABASE_DSN", dsn)
	t.Setenv("SKIN_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("SKIN_MIGRATIONS_DIR", migDir)
	return st, root
}

func cliAuditCount(t *testing.T, st *store.Mysql, action string) int {
	t.Helper()
	_, total, err := st.AdminAudit(context.Background(), "", action, 1, 10)
	if err != nil {
		t.Fatalf("audit rows for %s: %v", action, err)
	}
	return total
}

func runCLITest(args []string, stdin string) (int, string, string) {
	var out, errb bytes.Buffer
	code, _ := runCLI(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestCLIDispatchAndExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if code, handled := runCLI(nil, strings.NewReader(""), &out, &errb); handled || code != 0 {
		t.Fatalf("no args: code=%d handled=%v, want 0/false (start the server)", code, handled)
	}

	for _, flagName := range []string{"help", "-h", "--help"} {
		code, stdout, stderr := runCLITest([]string{flagName}, "")
		if code != 0 || stderr != "" {
			t.Errorf("%s: code=%d stderr=%q", flagName, code, stderr)
		}
		for _, want := range []string{"Usage:", "doctor", "set-password", "clear-custom-code", "maintenance", "migrate", "version"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s usage missing %q", flagName, want)
			}
		}
	}

	code, stdout, stderr := runCLITest([]string{"version"}, "")
	if code != 0 || !strings.HasPrefix(stdout, "skin-nexus ") {
		t.Errorf("version: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLITest([]string{"doctorr"}, "")
	if code != 2 {
		t.Errorf("unknown command exit = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("unknown command wrote to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, `unknown command "doctorr"`) || !strings.Contains(stderr, "Usage:") {
		t.Errorf("unknown command stderr = %q", stderr)
	}

	// -h on a command is a success, not a failure: the FlagSet already printed usage.
	code, stdout, _ = runCLITest([]string{"doctor", "-h"}, "")
	if code != 0 {
		t.Errorf("doctor -h exit = %d, want 0", code)
	}
	if !strings.Contains(stdout, "-json") {
		t.Errorf("doctor -h output missing flag docs: %q", stdout)
	}
}

func writeDoctorSignKey(t *testing.T, path string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// doctorFixture prepares dirs, key and a web/dist relative to the working dir
// so `skin-nexus doctor --json` sees a healthy site.
func doctorFixture(t *testing.T) string {
	t.Helper()
	_, root := cliFixture(t)
	dataDir := filepath.Join(root, "data")
	for _, d := range []string{"textures", "themes", "plugins"} {
		if err := os.MkdirAll(filepath.Join(dataDir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeDoctorSignKey(t, filepath.Join(dataDir, "sign-key.pem"))
	if err := os.MkdirAll(filepath.Join(root, "web", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "dist", "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	return root
}

type doctorJSON struct {
	Checks []struct {
		ID     string `json:"id"`
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"checks"`
}

func TestCLIDoctorJSON(t *testing.T) {
	doctorFixture(t)

	code, stdout, stderr := runCLITest([]string{"doctor", "--json"}, "")
	if code != 0 {
		t.Fatalf("healthy doctor exit = %d, stderr=%q\n%s", code, stderr, stdout)
	}
	if !strings.HasPrefix(stdout, "{") {
		t.Fatalf("doctor --json stdout is not JSON: %q", stdout)
	}
	var rep doctorJSON
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("decode doctor json: %v\n%s", err, stdout)
	}
	states := map[string]string{}
	for _, c := range rep.Checks {
		states[c.ID] = c.State
	}
	for id, want := range map[string]string{
		"config": "ok", "env": "ok", "database": "ok", "migrations": "ok", "dirs": "ok",
		"web_assets": "ok", "signing_key": "ok", "keyring": "ok", "smtp": "skip", "plugins": "ok",
	} {
		if states[id] != want {
			t.Errorf("check %s = %q, want %q (report %s)", id, states[id], want, stdout)
		}
	}

	// Break one check: the report is still printed, exit becomes 1.
	if err := os.Remove(filepath.Join("data", "sign-key.pem")); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLITest([]string{"doctor", "--json"}, "")
	if code != 1 {
		t.Fatalf("failing doctor exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "one or more checks failed") {
		t.Errorf("failing doctor stderr = %q", stderr)
	}
	var failed doctorJSON
	if err := json.Unmarshal([]byte(stdout), &failed); err != nil {
		t.Fatalf("failing doctor stdout is not JSON: %v\n%s", err, stdout)
	}
	sawFail := false
	for _, c := range failed.Checks {
		if c.ID == "signing_key" && c.State == "fail" {
			sawFail = true
		}
	}
	if !sawFail {
		t.Errorf("report missing signing_key fail: %s", stdout)
	}

	// Text mode: human table plus summary.
	code, stdout, _ = runCLITest([]string{"doctor"}, "")
	if code != 1 || !strings.Contains(stdout, "fail signing_key") {
		t.Errorf("text doctor code=%d output:\n%s", code, stdout)
	}
}

func TestCLIDoctorWithoutConfig(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "")
	code, stdout, stderr := runCLITest([]string{"doctor", "--json"}, "")
	if code != 1 {
		t.Fatalf("doctor without DSN exit = %d, want 1 (stderr %q)", code, stderr)
	}
	var rep doctorJSON
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("doctor without config did not print JSON: %v\n%s", err, stdout)
	}
	if len(rep.Checks) != 11 || rep.Checks[0].ID != "config" || rep.Checks[0].State != "fail" {
		t.Errorf("report = %+v", rep.Checks)
	}
}

func TestCLISetPasswordRevokesSessionsAndTokens(t *testing.T) {
	st, _ := cliFixture(t)
	ctx := context.Background()
	oldHash, err := auth.HashArgon2id("oldpassword1")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateUser(ctx, "alice@example.test", "alice", oldHash, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, "sid-old-1", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.SaveToken(ctx, ygg.Token{
		AccessToken: "ygg-access-1", ClientToken: "ygg-client-1", UserID: uid,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLITest([]string{"set-password", "ALICE@example.test"}, "newpassword1\n")
	if code != 0 {
		t.Fatalf("set-password exit = %d, stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "password updated for uid "+strconv.FormatInt(uid, 10)) {
		t.Errorf("stdout = %q", stdout)
	}
	if strings.Contains(stdout+stderr, "newpassword1") || strings.Contains(stdout+stderr, "oldpassword1") {
		t.Errorf("password echoed in output: %q %q", stdout, stderr)
	}

	if _, err := st.SessionUser(ctx, "sid-old-1"); err == nil {
		t.Error("old web session still resolves after set-password")
	}
	if ok, err := st.VerifyPassword(ctx, uid, "oldpassword1"); err != nil || ok {
		t.Errorf("old password still verifies: ok=%v err=%v", ok, err)
	}
	if ok, err := st.VerifyPassword(ctx, uid, "newpassword1"); err != nil || !ok {
		t.Errorf("new password does not verify: ok=%v err=%v", ok, err)
	}
	var liveTokens int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ygg_tokens WHERE user_id = ? AND invalidated = 0`, uid).Scan(&liveTokens); err != nil {
		t.Fatal(err)
	}
	if liveTokens != 0 {
		t.Errorf("%d yggdrasil token(s) survived set-password", liveTokens)
	}
	if got := cliAuditCount(t, st, "cli_set_password"); got != 1 {
		t.Errorf("cli_set_password audit rows = %d, want 1", got)
	}

	// By numeric uid (the CLI's other lookup branch).
	code, stdout, stderr = runCLITest([]string{"set-password", strconv.FormatInt(uid, 10)}, "thirdpassword\n")
	if code != 0 {
		t.Fatalf("set-password by uid exit = %d stderr=%q", code, stderr)
	}
	if ok, _ := st.VerifyPassword(ctx, uid, "thirdpassword"); !ok {
		t.Error("password set via uid lookup does not verify")
	}

	// Refusals leave the stored hash alone.
	for _, c := range []struct {
		name  string
		args  []string
		stdin string
		want  string
	}{
		{"short password", []string{"set-password", "alice"}, "short\n", "at least 8"},
		{"empty stdin", []string{"set-password", "alice"}, "", "no password on stdin"},
		{"unknown user", []string{"set-password", "nobody@example.test"}, "longenough1\n", "not found"},
		{"missing identifier", []string{"set-password"}, "", "usage:"},
	} {
		code, _, stderr := runCLITest(c.args, c.stdin)
		if code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: code=%d stderr=%q (want %q)", c.name, code, stderr, c.want)
		}
	}
	if ok, _ := st.VerifyPassword(ctx, uid, "thirdpassword"); !ok {
		t.Error("a refused set-password changed the stored password")
	}
}

func TestCLIDisable2FAClearsTOTPAndBackupCodes(t *testing.T) {
	st, _ := cliFixture(t)
	ctx := context.Background()
	box, err := plugin.NewSecretBox("", filepath.Join(t.TempDir(), "account-secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	st.SetAccountSecrets(box)
	uid, err := st.CreateUser(ctx, "alice@example.test", "alice", "hash", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePendingTOTP(ctx, uid, secret); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceBackupCodes(ctx, uid, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, "sid-keep", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLITest([]string{"disable-2fa", "ALICE@example.test"}, "")
	if code != 0 {
		t.Fatalf("disable-2fa exit = %d, stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "disabled for uid "+strconv.FormatInt(uid, 10)) {
		t.Errorf("stdout = %q", stdout)
	}
	if on, err := st.TOTPEnabled(ctx, uid); err != nil || on {
		t.Errorf("TOTP still enabled: on=%v err=%v", on, err)
	}
	if left, err := st.CountBackupCodesLeft(ctx, uid); err != nil || left != 0 {
		t.Errorf("backup codes left = %d err=%v", left, err)
	}
	if _, err := st.SessionUser(ctx, "sid-keep"); err != nil {
		t.Errorf("disable-2fa revoked a web session: %v", err)
	}
	var notes int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications WHERE uid = ? AND kind = 'security.totp_reset'`, uid).Scan(&notes); err != nil {
		t.Fatal(err)
	}
	if notes != 1 {
		t.Errorf("reset notifications = %d, want 1", notes)
	}
	if got := cliAuditCount(t, st, "cli_disable_2fa"); got != 1 {
		t.Errorf("cli_disable_2fa audit rows = %d, want 1", got)
	}

	// Nothing enrolled: a no-op message and no extra audit row.
	code, stdout, _ = runCLITest([]string{"disable-2fa", "alice"}, "")
	if code != 0 || !strings.Contains(stdout, "nothing changed") {
		t.Errorf("idempotent run: code=%d stdout=%q", code, stdout)
	}
	if got := cliAuditCount(t, st, "cli_disable_2fa"); got != 1 {
		t.Errorf("no-op run added audit rows: %d", got)
	}

	// By numeric uid works too.
	secret2, err := totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePendingTOTP(ctx, uid, secret2); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, uid, time.Now()); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLITest([]string{"disable-2fa", strconv.FormatInt(uid, 10)}, "")
	if code != 0 || !strings.Contains(stdout, "disabled for uid") {
		t.Fatalf("disable-2fa by uid exit = %d stderr=%q stdout=%q", code, stderr, stdout)
	}

	// Refusals.
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"unknown user", []string{"disable-2fa", "nobody@example.test"}, "not found"},
		{"missing identifier", []string{"disable-2fa"}, "usage:"},
	} {
		code, _, stderr := runCLITest(c.args, "")
		if code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: code=%d stderr=%q (want %q)", c.name, code, stderr, c.want)
		}
	}
}

func TestCLIClearCustomCodeKeepsOtherOptions(t *testing.T) {
	st, _ := cliFixture(t)
	ctx := context.Background()
	seed := map[string]string{
		"custom_css":          "body{display:none}",
		"custom_js":           "alert(1)",
		"custom_head_html":    "<meta name=x>",
		"site_name":           "KeepMe",
		"active_theme":        "default",
		"maintenance_message": "still here",
	}
	for k, v := range seed {
		if err := st.SetOption(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := runCLITest([]string{"clear-custom-code"}, "")
	if code != 0 {
		t.Fatalf("clear-custom-code exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "3 of 3") {
		t.Errorf("stdout = %q", stdout)
	}
	for _, k := range []string{"custom_css", "custom_js", "custom_head_html"} {
		v, _, err := st.GetOption(ctx, k)
		if err != nil || v != "" {
			t.Errorf("%s = %q (err %v), want empty", k, v, err)
		}
	}
	for _, k := range []string{"site_name", "active_theme", "maintenance_message"} {
		v, _, err := st.GetOption(ctx, k)
		if err != nil || v != seed[k] {
			t.Errorf("%s = %q (err %v), want %q untouched", k, v, err, seed[k])
		}
	}
	if got := cliAuditCount(t, st, "cli_clear_custom_code"); got != 1 {
		t.Errorf("cli_clear_custom_code audit rows = %d, want 1", got)
	}

	code, stdout, _ = runCLITest([]string{"clear-custom-code"}, "")
	if code != 0 || !strings.Contains(stdout, "0 of 3") {
		t.Errorf("second clear: code=%d stdout=%q", code, stdout)
	}
}

func TestCLIMaintenanceOnOffStatus(t *testing.T) {
	st, _ := cliFixture(t)
	ctx := context.Background()

	code, stdout, stderr := runCLITest([]string{"maintenance", "status"}, "")
	if code != 0 {
		t.Fatalf("status exit = %d stderr=%q", code, stderr)
	}
	for _, want := range []string{"maintenance: off", "block_protocols: off", "message: (empty"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("initial status missing %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLITest([]string{"maintenance", "on"}, "")
	if code != 0 {
		t.Fatalf("on exit = %d stderr=%q", code, stderr)
	}
	v, _, _ := st.GetOption(ctx, "maintenance_enabled")
	if v != "1" {
		t.Errorf("maintenance_enabled = %q, want 1", v)
	}
	if got := cliAuditCount(t, st, "cli_maintenance"); got != 1 {
		t.Errorf("cli_maintenance audit rows = %d, want 1", got)
	}
	if !strings.Contains(stdout, "maintenance: on") {
		t.Errorf("on stdout = %q", stdout)
	}

	// A second `on` is a no-op and writes no audit row.
	code, stdout, _ = runCLITest([]string{"maintenance", "on"}, "")
	if code != 0 || !strings.Contains(stdout, "unchanged") {
		t.Errorf("repeat on: code=%d stdout=%q", code, stdout)
	}
	if got := cliAuditCount(t, st, "cli_maintenance"); got != 1 {
		t.Errorf("repeat on wrote an audit row (count %d)", got)
	}

	if err := st.SetOption(ctx, "maintenance_block_protocols", "1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOption(ctx, "maintenance_message", "line one\nline two "+strings.Repeat("x", 100)); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = runCLITest([]string{"maintenance"}, "")
	if code != 0 || !strings.Contains(stdout, "maintenance: on") || !strings.Contains(stdout, "block_protocols: on") {
		t.Errorf("default-arg status: code=%d\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "message: line one line two ") || !strings.Contains(stdout, "…") {
		t.Errorf("status should collapse newlines and truncate the message:\n%s", stdout)
	}

	code, _, stderr = runCLITest([]string{"maintenance", "off"}, "")
	if code != 0 {
		t.Fatalf("off exit = %d stderr=%q", code, stderr)
	}
	v, _, _ = st.GetOption(ctx, "maintenance_enabled")
	if v != "0" {
		t.Errorf("maintenance_enabled = %q, want 0", v)
	}
	if got := cliAuditCount(t, st, "cli_maintenance"); got != 2 {
		t.Errorf("cli_maintenance audit rows after off = %d, want 2", got)
	}

	code, _, stderr = runCLITest([]string{"maintenance", "maybe"}, "")
	if code != 1 || !strings.Contains(stderr, "unknown argument") {
		t.Errorf("bogus action: code=%d stderr=%q", code, stderr)
	}
}

func TestCLIBackupWritesSQLiteSnapshot(t *testing.T) {
	_, root := cliFixture(t)
	out := filepath.Join(root, "manual copy.db")
	code, stdout, stderr := runCLITest([]string{"backup", "--out", out}, "")
	if code != 0 {
		t.Fatalf("backup --out exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "backup written:") || !strings.Contains(stdout, out) {
		t.Errorf("stdout = %q", stdout)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(out)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('users','schema_migrations')`).Scan(&tables); err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	if tables != 2 {
		t.Errorf("snapshot has %d of the expected tables, want 2", tables)
	}

	// Default target lands under <data>/backups/manual-<UTC>.db.
	code, stdout, stderr = runCLITest([]string{"backup"}, "")
	if code != 0 {
		t.Fatalf("default backup exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, filepath.Join("backups", "manual-")) || !strings.HasSuffix(strings.TrimSpace(stdout), "bytes)") {
		t.Errorf("default backup stdout = %q", stdout)
	}

	// An existing snapshot is never overwritten.
	code, _, stderr = runCLITest([]string{"backup", "--out", out}, "")
	if code != 1 || !strings.Contains(stderr, "already exists") {
		t.Errorf("overwrite attempt: code=%d stderr=%q", code, stderr)
	}
}
