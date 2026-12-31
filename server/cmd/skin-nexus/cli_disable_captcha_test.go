package main

// cli_disable_captcha_test.go — M4: the escape hatch turns the provider off,
// keeps the saved keys, writes one audit row, and is idempotent.

import (
	"context"
	"strings"
	"testing"
)

func TestCLIDisableCaptchaTurnsProviderOff(t *testing.T) {
	st, _ := cliFixture(t)
	ctx := context.Background()

	// Already off (no option row): no-op message and no audit row.
	code, stdout, stderr := runCLITest([]string{"disable-captcha"}, "")
	if code != 0 || !strings.Contains(stdout, "not enabled") {
		t.Fatalf("no-op run: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if got := cliAuditCount(t, st, "cli_disable_captcha"); got != 0 {
		t.Errorf("no-op run wrote %d audit row(s)", got)
	}

	for k, v := range map[string]string{
		"captcha_provider":   "turnstile",
		"captcha_site_key":   "site-key",
		"captcha_secret_key": "secret-key",
	} {
		if err := st.SetOption(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr = runCLITest([]string{"disable-captcha"}, "")
	if code != 0 || !strings.Contains(stdout, "provider was turnstile") {
		t.Fatalf("disable run: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if v, ok, err := st.GetOption(ctx, "captcha_provider"); err != nil || !ok || v != "none" {
		t.Errorf("captcha_provider = %q ok=%v err=%v, want none", v, ok, err)
	}
	// The keys stay stored so re-enabling is one provider save.
	if v, ok, _ := st.GetOption(ctx, "captcha_site_key"); !ok || v != "site-key" {
		t.Errorf("captcha_site_key changed: %q", v)
	}
	if v, ok, _ := st.GetOption(ctx, "captcha_secret_key"); !ok || v != "secret-key" {
		t.Errorf("captcha_secret_key changed: %q", v)
	}
	if got := cliAuditCount(t, st, "cli_disable_captcha"); got != 1 {
		t.Errorf("cli_disable_captcha audit rows = %d, want 1", got)
	}

	// Second run reports nothing changed and adds no audit row.
	code, stdout, _ = runCLITest([]string{"disable-captcha"}, "")
	if code != 0 || !strings.Contains(stdout, "nothing changed") {
		t.Errorf("idempotent run: code=%d stdout=%q", code, stdout)
	}
	if got := cliAuditCount(t, st, "cli_disable_captcha"); got != 1 {
		t.Errorf("idempotent run added audit rows: %d", got)
	}

	// Arguments are refused with a usage message.
	code, _, stderr = runCLITest([]string{"disable-captcha", "turnstile"}, "")
	if code != 1 || !strings.Contains(stderr, "usage:") {
		t.Errorf("extra args: code=%d stderr=%q", code, stderr)
	}
}
