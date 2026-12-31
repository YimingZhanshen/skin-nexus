package store

// Account security store (M3): TOTP secrets, backup codes, login challenges
// and richer web-session rows. The crypto (AES-256-GCM box) is injected so
// this package never owns key material; the TOTP math lives in internal/totp.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/totp"
)

// SecretCodec encrypts TOTP secrets at rest. plugin.SecretBox implements it
// (SealString/OpenString); main wires an independent box for the account data.
type SecretCodec interface {
	SealString(string) (ciphertext, nonce []byte, err error)
	OpenString(ciphertext, nonce []byte) (string, error)
}

var (
	// ErrTOTPAlreadyEnabled: a confirmed TOTP row exists; pending setup and
	// enable calls must not replace it.
	ErrTOTPAlreadyEnabled = errors.New("store: totp already enabled")
	// ErrTOTPNotStarted: enable was called without a pending setup row.
	ErrTOTPNotStarted = errors.New("store: totp setup not started")
)

// MaxChallengeAttempts is the number of wrong codes a login challenge absorbs
// before it is discarded (the fifth wrong code burns it).
const MaxChallengeAttempts = 5

// SetAccountSecrets installs the codec used for TOTP secrets at rest.
func (m *Mysql) SetAccountSecrets(c SecretCodec) { m.accountSecrets = c }

func sealSecret(c SecretCodec, plain string) (string, error) {
	if c == nil {
		return "", errors.New("store: account secret box not configured")
	}
	ct, nonce, err := c.SealString(plain)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(nonce) + ":" + base64.StdEncoding.EncodeToString(ct), nil
}

func openSecret(c SecretCodec, enc string) (string, error) {
	if c == nil {
		return "", errors.New("store: account secret box not configured")
	}
	nonceB64, ctB64, ok := strings.Cut(enc, ":")
	if !ok {
		return "", errors.New("store: malformed encrypted secret")
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil {
		return "", fmt.Errorf("store: decode secret nonce: %w", err)
	}
	ct, err := base64.StdEncoding.DecodeString(ctB64)
	if err != nil {
		return "", fmt.Errorf("store: decode secret ciphertext: %w", err)
	}
	return c.OpenString(ct, nonce)
}

// ---- TOTP ----

// TOTPEnabled reports whether uid has confirmed TOTP. A pending (enabled=0)
// row, or no row at all, answers false.
func (m *Mysql) TOTPEnabled(ctx context.Context, uid int64) (bool, error) {
	var en int
	err := m.db.QueryRowContext(ctx, `SELECT enabled FROM user_totp WHERE uid = ?`, uid).Scan(&en)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return en == 1, nil
}

// CreatePendingTOTP seals secret and stores it as an unconfirmed row. An
// earlier pending secret is replaced; a confirmed row is never overwritten.
func (m *Mysql) CreatePendingTOTP(ctx context.Context, uid int64, secret string) error {
	enc, err := sealSecret(m.accountSecrets, secret)
	if err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var enabled int
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM user_totp WHERE uid = ?`, uid).Scan(&enabled)
	if err == nil && enabled == 1 {
		return ErrTOTPAlreadyEnabled
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_totp WHERE uid = ? AND enabled = 0`, uid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_totp (uid, secret_enc, enabled, last_used_step, created_at) VALUES (?,?,0,0,?)`,
		uid, enc, m.now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyPendingTOTP checks a code against the unconfirmed secret (enable
// step). No replay guard applies before TOTP is switched on.
func (m *Mysql) VerifyPendingTOTP(ctx context.Context, uid int64, code string, now time.Time) (bool, error) {
	var enc string
	err := m.db.QueryRowContext(ctx,
		`SELECT secret_enc FROM user_totp WHERE uid = ? AND enabled = 0`, uid).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrTOTPNotStarted
	}
	if err != nil {
		return false, err
	}
	secret, err := openSecret(m.accountSecrets, enc)
	if err != nil {
		return false, err
	}
	_, ok := totp.Validate(secret, code, now)
	return ok, nil
}

// EnableTOTP flips the pending row to confirmed (guarded on enabled=0).
func (m *Mysql) EnableTOTP(ctx context.Context, uid int64, now time.Time) error {
	res, err := m.db.ExecContext(ctx,
		`UPDATE user_totp SET enabled = 1, enabled_at = ? WHERE uid = ? AND enabled = 0`, now.UTC(), uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var one int
		if err := m.db.QueryRowContext(ctx, `SELECT 1 FROM user_totp WHERE uid = ?`, uid).Scan(&one); err == nil {
			return ErrTOTPAlreadyEnabled
		}
		return ErrTOTPNotStarted
	}
	return nil
}

// DisableTOTP removes the TOTP row and every backup code in one transaction.
// It reports whether a confirmed TOTP row existed.
func (m *Mysql) DisableTOTP(ctx context.Context, uid int64) (bool, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var enabled int
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM user_totp WHERE uid = ?`, uid).Scan(&enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	existed := err == nil && enabled == 1
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_backup_codes WHERE uid = ?`, uid); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_totp WHERE uid = ?`, uid); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return existed, nil
}

// VerifyTOTP checks a code against the confirmed secret and advances
// last_used_step atomically. A step already consumed (replay) answers false.
func (m *Mysql) VerifyTOTP(ctx context.Context, uid int64, code string, now time.Time) (bool, error) {
	var enc string
	var enabled int
	err := m.db.QueryRowContext(ctx,
		`SELECT secret_enc, enabled FROM user_totp WHERE uid = ?`, uid).Scan(&enc, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if enabled != 1 {
		return false, nil
	}
	secret, err := openSecret(m.accountSecrets, enc)
	if err != nil {
		return false, err
	}
	step, ok := totp.Validate(secret, code, now)
	if !ok {
		return false, nil
	}
	res, err := m.db.ExecContext(ctx,
		`UPDATE user_totp SET last_used_step = ? WHERE uid = ? AND enabled = 1 AND last_used_step < ?`,
		step, uid, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil // same step used before: replay
	}
	return true, nil
}

// ---- backup codes ----

// ReplaceBackupCodes swaps the whole set for uid in one transaction.
func (m *Mysql) ReplaceBackupCodes(ctx context.Context, uid int64, hashes []string) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := replaceBackupCodesTx(ctx, tx, uid, hashes, m.now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceBackupCodesTx(ctx context.Context, tx *dbx.Tx, uid int64, hashes []string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_backup_codes WHERE uid = ?`, uid); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_backup_codes (uid, code_hash, created_at) VALUES (?,?,?)`, uid, h, now); err != nil {
			return err
		}
	}
	return nil
}

// ConsumeBackupCode marks one unused code for uid as used. RowsAffected==1 is
// the single-use gate: two concurrent requests with the same code yield one
// true and one false.
func (m *Mysql) ConsumeBackupCode(ctx context.Context, uid int64, hash string) (bool, error) {
	res, err := m.db.ExecContext(ctx,
		`UPDATE user_backup_codes SET used_at = ? WHERE uid = ? AND code_hash = ? AND used_at IS NULL`,
		m.now().UTC(), uid, hash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// CountBackupCodesLeft returns how many unused backup codes uid has.
func (m *Mysql) CountBackupCodesLeft(ctx context.Context, uid int64) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_backup_codes WHERE uid = ? AND used_at IS NULL`, uid).Scan(&n)
	return n, err
}

// ---- login challenges (second-factor step) ----

// LoginChallenge is the row the 2FA login step reads.
type LoginChallenge struct {
	UID      int64
	Purpose  string
	Attempts int
}

// CreateLoginChallenge stores a hashed challenge token. Expired rows are
// swept on write so the table stays tiny without a cron job.
func (m *Mysql) CreateLoginChallenge(ctx context.Context, tokenHash string, uid int64, purpose string, expires time.Time) error {
	now := m.now().UTC()
	_, _ = m.db.ExecContext(ctx, `DELETE FROM login_challenges WHERE expires_at < ?`, now.Add(-time.Hour))
	_, err := m.db.ExecContext(ctx,
		`INSERT INTO login_challenges (token_hash, uid, purpose, attempts, expires_at, created_at) VALUES (?,?,?,0,?,?)`,
		tokenHash, uid, purpose, expires.UTC(), now)
	return err
}

// LoadLoginChallenge returns a live challenge for purpose. Missing, expired,
// wrong-purpose or exhausted rows answer ok=false (dead rows are deleted).
func (m *Mysql) LoadLoginChallenge(ctx context.Context, tokenHash, purpose string, now time.Time) (LoginChallenge, bool, error) {
	var c LoginChallenge
	var exp time.Time
	err := m.db.QueryRowContext(ctx,
		`SELECT uid, purpose, attempts, expires_at FROM login_challenges WHERE token_hash = ?`, tokenHash).
		Scan(&c.UID, &c.Purpose, &c.Attempts, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return LoginChallenge{}, false, nil
	}
	if err != nil {
		return LoginChallenge{}, false, err
	}
	if c.Purpose != purpose || !now.Before(exp) || c.Attempts >= MaxChallengeAttempts {
		_, _ = m.db.ExecContext(ctx, `DELETE FROM login_challenges WHERE token_hash = ?`, tokenHash)
		return LoginChallenge{}, false, nil
	}
	return c, true, nil
}

// BumpLoginChallenge counts one wrong code against the challenge.
func (m *Mysql) BumpLoginChallenge(ctx context.Context, tokenHash string) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE login_challenges SET attempts = attempts + 1 WHERE token_hash = ?`, tokenHash)
	return err
}

// ConsumeLoginChallenge deletes a challenge once; ok=false means it was
// already consumed (a concurrent attempt won).
func (m *Mysql) ConsumeLoginChallenge(ctx context.Context, tokenHash string) (bool, error) {
	res, err := m.db.ExecContext(ctx, `DELETE FROM login_challenges WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ---- web session metadata ----

// UserSession is one row of the login-devices list. ID is the first 16 hex
// characters of the stored token digest — irreversible, stable enough to name
// a row, and never the session cookie itself.
type UserSession struct {
	ID         string     `json:"id"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastAuthAt *time.Time `json:"last_auth_at"`
	IP         string     `json:"ip"`
	UserAgent  string     `json:"user_agent"`
	Current    bool       `json:"current"`
}

// truncateRunes bounds a column value (VARCHAR(255) counts characters).
func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// CreateSessionMeta is CreateSession plus the device metadata the security
// page lists. last_auth_at starts at creation so a brand-new session can do a
// sensitive action without immediately re-entering the password.
func (m *Mysql) CreateSessionMeta(ctx context.Context, token string, uid int64, expires time.Time, ip, userAgent string) error {
	now := m.now().UTC()
	_, err := m.db.ExecContext(ctx,
		`INSERT INTO web_sessions (token, user_id, expires_at, ip, user_agent, last_auth_at) VALUES (?,?,?,?,?,?)`,
		credentialDigest(token), uid, expires.UTC(), truncateRunes(ip, 45), truncateRunes(userAgent, 255), now)
	return err
}

// ListUserSessions returns uid's live sessions, newest first.
func (m *Mysql) ListUserSessions(ctx context.Context, uid int64, currentToken string) ([]UserSession, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT token, created_at, expires_at, last_auth_at, ip, user_agent
		 FROM web_sessions WHERE user_id = ? AND expires_at > ? ORDER BY created_at DESC`,
		uid, m.now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cur := credentialDigest(currentToken)
	out := []UserSession{}
	for rows.Next() {
		var tok, ip, ua string
		var created, exp time.Time
		var last sql.NullTime
		if err := rows.Scan(&tok, &created, &exp, &last, &ip, &ua); err != nil {
			return nil, err
		}
		id := tok
		if len(id) > 16 {
			id = id[:16]
		}
		s := UserSession{ID: id, CreatedAt: created.UTC(), ExpiresAt: exp.UTC(), IP: ip, UserAgent: ua, Current: cur != "" && tok == cur}
		if last.Valid {
			t := last.Time.UTC()
			s.LastAuthAt = &t
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RevokeSessionByPrefix deletes the session whose id prefix matches (16 hex
// characters of the stored digest). Scope is the caller's own uid.
func (m *Mysql) RevokeSessionByPrefix(ctx context.Context, uid int64, prefix string) (bool, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM web_sessions WHERE user_id = ? AND substr(token, 1, 16) = ?`, uid, prefix)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RevokeOtherSessions deletes every session of uid except the caller's own.
func (m *Mysql) RevokeOtherSessions(ctx context.Context, uid int64, currentToken string) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM web_sessions WHERE user_id = ? AND token <> ?`, uid, credentialDigest(currentToken))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// SessionLastAuth reports when the session last passed a password (2FA) check.
// ok=false covers unknown, expired and never-re-authed sessions.
func (m *Mysql) SessionLastAuth(ctx context.Context, uid int64, token string) (time.Time, bool, error) {
	var last sql.NullTime
	err := m.db.QueryRowContext(ctx,
		`SELECT last_auth_at FROM web_sessions WHERE token = ? AND user_id = ? AND expires_at > ?`,
		credentialDigest(token), uid, m.now().UTC()).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if !last.Valid {
		return time.Time{}, false, nil
	}
	return last.Time.UTC(), true, nil
}

// TouchLastAuth records a successful re-authentication on the caller's session.
func (m *Mysql) TouchLastAuth(ctx context.Context, uid int64, token string, now time.Time) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE web_sessions SET last_auth_at = ? WHERE token = ? AND user_id = ?`,
		now.UTC(), credentialDigest(token), uid)
	return err
}

// PasswordUsable reports whether uid can authenticate with a password at all
// (accounts created purely through an external identity carry algo "none").
func (m *Mysql) PasswordUsable(ctx context.Context, uid int64) (bool, error) {
	var algo string
	err := m.db.QueryRowContext(ctx, `SELECT password_algo FROM users WHERE id = ?`, uid).Scan(&algo)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	return algo != "none", nil
}
