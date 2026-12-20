package store

// passkeys.go — WebAuthn credentials (M6) and short-lived ceremony rows.
//
// public_key holds the serialized webauthn.Credential (JSON): the library's
// own storage guidance allows an opaque record, and the credential JSON keeps
// the COSE key, attestation type/format, flags and sign counter together. The
// other columns mirror the parts the host queries or shows so login updates
// and the passkey list never have to decode the blob.

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Passkey is one stored WebAuthn credential.
type Passkey struct {
	ID             int64
	UID            int64
	CredentialID   string // base64url (raw, no padding) of the credential ID bytes
	PublicKey      string // serialized credential JSON (opaque to SQL)
	SignCount      int64
	AAGUID         string
	Name           string
	Transports     string // comma-separated
	BackupEligible bool
	BackupState    bool
	CreatedAt      time.Time
	LastUsedAt     *time.Time
}

// PasskeyCeremony is a consumed ceremony row: the SessionData JSON plus the
// user the registration belongs to (0 for a discoverable login).
type PasskeyCeremony struct {
	UID       int64
	Kind      string
	Session   string
	ExpiresAt time.Time
}

const passkeyCols = `id, uid, credential_id, public_key, sign_count, aaguid, name, transports, backup_eligible, backup_state, created_at, last_used_at`

func scanPasskey(row interface{ Scan(...any) error }) (Passkey, error) {
	var p Passkey
	var be, bs int
	var last sql.NullTime
	if err := row.Scan(&p.ID, &p.UID, &p.CredentialID, &p.PublicKey, &p.SignCount,
		&p.AAGUID, &p.Name, &p.Transports, &be, &bs, &p.CreatedAt, &last); err != nil {
		return Passkey{}, err
	}
	p.BackupEligible = be == 1
	p.BackupState = bs == 1
	p.CreatedAt = p.CreatedAt.UTC()
	if last.Valid {
		t := last.Time.UTC()
		p.LastUsedAt = &t
	}
	return p, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// CreatePasskey stores one credential. A duplicate credential_id maps to
// ErrDuplicate (the unique index is the arbiter across concurrent finishes).
func (m *Mysql) CreatePasskey(ctx context.Context, p Passkey) (int64, error) {
	id, err := m.db.InsertReturningID(ctx,
		`INSERT INTO user_passkeys
		 (uid, credential_id, public_key, sign_count, aaguid, name, transports, backup_eligible, backup_state, created_at, last_used_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,NULL)`,
		p.UID, p.CredentialID, p.PublicKey, p.SignCount, p.AAGUID, p.Name, p.Transports,
		boolInt(p.BackupEligible), boolInt(p.BackupState), m.now().UTC())
	if err != nil {
		if isDupKey(err) {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return id, nil
}

// PasskeyByCredentialID finds the credential a login assertion names.
func (m *Mysql) PasskeyByCredentialID(ctx context.Context, credentialID string) (Passkey, bool, error) {
	row := m.db.QueryRowContext(ctx,
		`SELECT `+passkeyCols+` FROM user_passkeys WHERE credential_id = ?`, credentialID)
	p, err := scanPasskey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Passkey{}, false, nil
	}
	if err != nil {
		return Passkey{}, false, err
	}
	return p, true, nil
}

// PasskeysByUser lists every credential of one account, oldest first.
func (m *Mysql) PasskeysByUser(ctx context.Context, uid int64) ([]Passkey, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT `+passkeyCols+` FROM user_passkeys WHERE uid = ? ORDER BY id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Passkey, 0)
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// CountPasskeys counts the account's credentials.
func (m *Mysql) CountPasskeys(ctx context.Context, uid int64) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_passkeys WHERE uid = ?`, uid).Scan(&n)
	return n, err
}

// RenamePasskey changes the display name of one credential owned by uid.
func (m *Mysql) RenamePasskey(ctx context.Context, uid, id int64, name string) error {
	res, err := m.db.ExecContext(ctx,
		`UPDATE user_passkeys SET name = ? WHERE id = ? AND uid = ?`, name, id, uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	// MySQL reports 0 changed rows when the new name equals the old one.
	var one int
	err = m.db.QueryRowContext(ctx,
		`SELECT 1 FROM user_passkeys WHERE id = ? AND uid = ?`, id, uid).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// DeletePasskey removes one credential owned by uid in a transaction,
// refusing when the account would be left with no way to sign in (no
// password, no other passkey, no external identity). ErrNotFound means no
// such passkey for this user; ErrLastLoginMethod means the account would be
// locked out.
func (m *Mysql) DeletePasskey(ctx context.Context, uid, id int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var one int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM user_passkeys WHERE id = ? AND uid = ?`, id, uid).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var others, identities int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_passkeys WHERE uid = ? AND id <> ?`, uid, id).Scan(&others); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM external_identities WHERE uid = ?`, uid).Scan(&identities); err != nil {
		return err
	}
	var algo string
	err = tx.QueryRowContext(ctx, `SELECT password_algo FROM users WHERE id = ?`, uid).Scan(&algo)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if algo == "none" && others == 0 && identities == 0 {
		return ErrLastLoginMethod
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM user_passkeys WHERE id = ? AND uid = ?`, id, uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}

// DeletePasskeysByUser removes every credential and pending ceremony of an
// account (operator reset) in one transaction and reports how many
// credentials were deleted.
func (m *Mysql) DeletePasskeysByUser(ctx context.Context, uid int64) (int64, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM user_passkeys WHERE uid = ?`, uid)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE uid = ?`, uid); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// UpdatePasskeyAfterLogin persists the credential state after a verified
// assertion: the advanced sign counter, the refreshed credential record
// (flags may advance) and the last-used timestamp.
func (m *Mysql) UpdatePasskeyAfterLogin(ctx context.Context, id, signCount int64, backupState bool, credentialJSON string, lastUsed time.Time) error {
	res, err := m.db.ExecContext(ctx,
		`UPDATE user_passkeys SET sign_count = ?, backup_state = ?, public_key = ?, last_used_at = ? WHERE id = ?`,
		signCount, boolInt(backupState), credentialJSON, lastUsed.UTC(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- ceremonies ----

// CreatePasskeyCeremony stores a hashed ceremony token and its session JSON.
// Expired rows are swept on write so the table stays tiny without a cron job.
func (m *Mysql) CreatePasskeyCeremony(ctx context.Context, tokenHash string, uid int64, kind, sessionJSON string, expires time.Time) error {
	now := m.now().UTC()
	_, _ = m.db.ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE expires_at < ?`, now)
	_, err := m.db.ExecContext(ctx,
		`INSERT INTO passkey_ceremonies (token_hash, uid, kind, session_json, expires_at, created_at)
		 VALUES (?,?,?,?,?,?)`,
		tokenHash, uid, kind, sessionJSON, expires.UTC(), now)
	return err
}

// ConsumePasskeyCeremony loads and deletes a ceremony row in one transaction,
// so a concurrent finish can win only once. Missing, already-consumed,
// wrong-kind or expired rows answer ok=false (expired rows are still removed).
func (m *Mysql) ConsumePasskeyCeremony(ctx context.Context, tokenHash, kind string, now time.Time) (PasskeyCeremony, bool, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return PasskeyCeremony{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var c PasskeyCeremony
	var exp time.Time
	err = tx.QueryRowContext(ctx,
		`SELECT uid, kind, session_json, expires_at FROM passkey_ceremonies WHERE token_hash = ?`, tokenHash).
		Scan(&c.UID, &c.Kind, &c.Session, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return PasskeyCeremony{}, false, nil
	}
	if err != nil {
		return PasskeyCeremony{}, false, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM passkey_ceremonies WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return PasskeyCeremony{}, false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return PasskeyCeremony{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return PasskeyCeremony{}, false, err
	}
	if c.Kind != kind || !now.Before(exp) {
		return PasskeyCeremony{}, false, nil
	}
	c.ExpiresAt = exp.UTC()
	return c, true, nil
}

// PurgeExpiredPasskeyCeremonies removes ceremony rows past expiry (janitor).
func (m *Mysql) PurgeExpiredPasskeyCeremonies(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM passkey_ceremonies WHERE expires_at < ?`, m.now().UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
