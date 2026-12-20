package totp

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"net/url"
	"strings"
	"testing"
	"time"
)

// RFC 4226 Appendix D test secret: ASCII "12345678901234567890".
var rfcSecret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))

// RFC 4226 Appendix D: HOTP with counters 0..9. TOTP step == counter, so
// time.Unix(counter*30, 0) yields the same six digits.
func TestRFC4226Vectors(t *testing.T) {
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for c, w := range want {
		got, err := CodeAt(rfcSecret, time.Unix(int64(c)*30, 0))
		if err != nil {
			t.Fatalf("counter %d: %v", c, err)
		}
		if got != w {
			t.Errorf("counter %d: got %s, want %s", c, got, w)
		}
	}
}

// RFC 6238 Appendix B (SHA-1 rows), last six digits of the published 8-digit
// values.
func TestRFC6238Vectors(t *testing.T) {
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}
	for _, c := range cases {
		got, err := CodeAt(rfcSecret, time.Unix(c.unix, 0))
		if err != nil {
			t.Fatalf("t=%d: %v", c.unix, err)
		}
		if got != c.want {
			t.Errorf("t=%d: got %s, want %s", c.unix, got, c.want)
		}
	}
}

func TestValidateSkewWindowAndStep(t *testing.T) {
	now := time.Unix(1700000015, 0) // mid-step
	curStep := now.Unix() / Period
	for d := int64(-2); d <= 2; d++ {
		ts := time.Unix((curStep+d)*Period+1, 0)
		code, err := CodeAt(rfcSecret, ts)
		if err != nil {
			t.Fatal(err)
		}
		step, ok := Validate(rfcSecret, code, now)
		if d >= -1 && d <= 1 {
			if !ok || step != curStep+d {
				t.Errorf("offset %d: ok=%v step=%d, want step %d", d, ok, step, curStep+d)
			}
		} else if ok {
			t.Errorf("offset %d should be outside the window (matched %d)", d, step)
		}
	}
}

func TestValidateRejectsMalformed(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12345 ", "١٢٣٤٥٦"} {
		if _, ok := Validate(rfcSecret, bad, now); ok {
			t.Errorf("code %q accepted", bad)
		}
	}
	if _, ok := Validate("not-base32!!", "123456", now); ok {
		t.Error("malformed secret accepted")
	}
}

func TestGenerateSecretAndURIRoundTrip(t *testing.T) {
	sec, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(sec)
	if err != nil || len(raw) != SecretSize {
		t.Fatalf("secret %q decodes to %d bytes (err %v), want %d", sec, len(raw), err, SecretSize)
	}
	now := time.Unix(1700000000, 0)
	code, err := CodeAt(sec, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Validate(sec, code, now); !ok {
		t.Fatalf("fresh secret does not validate its own code %s", code)
	}

	uri := OTPAuthURI("SkinNexus", "alice@example.test", sec)
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("uri %q: %v", uri, err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("uri scheme/host = %s/%s", u.Scheme, u.Host)
	}
	if !strings.Contains(u.Path, "SkinNexus:alice@example.test") {
		t.Errorf("label path = %q", u.Path)
	}
	q := u.Query()
	if q.Get("secret") != sec || q.Get("issuer") != "SkinNexus" || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
		t.Errorf("query = %v", q)
	}
}

func TestBackupCodesFormatNormalizeAndHash(t *testing.T) {
	codes, err := GenerateBackupCodes(BackupCodeCount)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != BackupCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != BackupCodeLength+1 || c[5] != '-' {
			t.Errorf("code %q has the wrong shape", c)
		}
		for _, r := range strings.ReplaceAll(c, "-", "") {
			if !strings.ContainsRune(backupAlphabet, r) {
				t.Errorf("code %q contains %q outside the unambiguous alphabet", c, r)
			}
		}
		n := NormalizeBackupCode(c)
		if len(n) != BackupCodeLength || strings.Contains(n, "-") {
			t.Errorf("normalized %q wrong", n)
		}
		if seen[n] {
			t.Errorf("duplicate code %q", c)
		}
		seen[n] = true
		sum := sha256.Sum256([]byte(n))
		if HashBackupCode(n) != hex.EncodeToString(sum[:]) {
			t.Errorf("hash mismatch for %q", n)
		}
	}
	if NormalizeBackupCode("  AB-Cd ef\t") != "abcdef" {
		t.Errorf("normalize = %q", NormalizeBackupCode("  AB-Cd ef\t"))
	}
}
