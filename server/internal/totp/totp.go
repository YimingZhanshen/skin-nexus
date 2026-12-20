// Package totp implements RFC 6238 TOTP (HMAC-SHA1, 6 digits, 30 s steps)
// and the one-time backup codes that go with it. It holds no state: the store
// owns persistence, replay protection and at-rest encryption.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	Digits     = 6
	Period     = 30 // seconds per step
	SkewSteps  = 1  // accepted steps before and after the current one
	SecretSize = 20 // RFC 4226 recommends 160 bits
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateSecret returns a fresh random secret, base32 without padding.
func GenerateSecret() (string, error) {
	b := make([]byte, SecretSize)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.NewReplacer(" ", "", "-", "").Replace(s)
	if s == "" {
		return nil, fmt.Errorf("totp: empty secret")
	}
	return b32.DecodeString(s)
}

func hotp(key []byte, counter uint64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) |
		(uint32(sum[off+1]) << 16) |
		(uint32(sum[off+2]) << 8) |
		uint32(sum[off+3])
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, code%mod)
}

func stepFor(t time.Time) int64 { return t.Unix() / Period }

// CodeAt returns the 6-digit code for the step containing t.
func CodeAt(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	return hotp(key, uint64(stepFor(t)), Digits), nil
}

// Validate checks code against the current step and the two neighbours.
// It returns the matched step so the caller can enforce replay protection.
func Validate(secret, code string, now time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != Digits {
		return 0, false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return 0, false
		}
	}
	key, err := decodeSecret(secret)
	if err != nil {
		return 0, false
	}
	cur := stepFor(now)
	var matched int64
	found := false
	for d := int64(-SkewSteps); d <= SkewSteps; d++ {
		step := cur + d
		if step < 0 {
			continue
		}
		want := hotp(key, uint64(step), Digits)
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			matched = step
			found = true
		}
	}
	return matched, found
}

// OTPAuthURI builds the otpauth:// URI authenticator apps import.
func OTPAuthURI(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", strings.ToUpper(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", strconv.Itoa(Digits))
	q.Set("period", strconv.Itoa(Period))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// ---- backup codes ----

const (
	BackupCodeLength = 10
	BackupCodeCount  = 10
	// No 0/O, 1/I/L: the code is read off a screen and typed by hand.
	backupAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

// GenerateBackupCode returns one 10-character code, displayed as XXXXX-XXXXX.
func GenerateBackupCode() (string, error) {
	const n = BackupCodeLength
	max := byte(256 - (256 % len(backupAlphabet)))
	out := make([]byte, 0, n)
	buf := make([]byte, 16)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if int(b) >= int(max) {
				continue
			}
			out = append(out, backupAlphabet[int(b)%len(backupAlphabet)])
			if len(out) == n {
				break
			}
		}
	}
	return string(out[:5]) + "-" + string(out[5:]), nil
}

// GenerateBackupCodes returns n fresh codes in display form.
func GenerateBackupCodes(n int) ([]string, error) {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		c, err := GenerateBackupCode()
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// NormalizeBackupCode strips separators and lowercases so typing with or
// without the hyphen (any case) lands on the same stored hash.
func NormalizeBackupCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.NewReplacer("-", "", " ", "", "\t", "").Replace(s)
}

// HashBackupCode is the at-rest form of an already-normalized backup code.
func HashBackupCode(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}
