package store

// external_login.go — third-party login bindings (M5) and the short-lived
// OAuth state/PKCE rows the core sign-in flow consumes. The verifier is sealed
// with the account secret box (same codec as TOTP secrets), never stored plain.

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ExternalIdentity is one (plugin, provider, subject) binding to a user.
type ExternalIdentity struct {
	ID            int64
	UID           int64
	Plugin        string
	Provider      string
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
	CreatedAt     time.Time
	LastLoginAt   *time.Time
}

// ExternalLoginState is a consumed state row with its decrypted PKCE verifier.
type ExternalLoginState struct {
	Plugin    string
	Provider  string
	Intent    string
	UID       int64
	Verifier  string
	NextPath  string
	ExpiresAt time.Time
}

// ErrLastLoginMethod: removing this binding would leave the account with no
// way to sign in (no password, no other identity, no passkey).
var ErrLastLoginMethod = errors.New("store: last login method")

const externalIdentityCols = `id, uid, plugin, provider, subject, email, email_verified, display_name, created_at, last_login_at`

func scanExternalIdentity(row interface{ Scan(...any) error }) (ExternalIdentity, error) {
	var e ExternalIdentity
	var ev int
	var last sql.NullTime
	if err := row.Scan(&e.ID, &e.UID, &e.Plugin, &e.Provider, &e.Subject, &e.Email,
		&ev, &e.DisplayName, &e.CreatedAt, &last); err != nil {
		return ExternalIdentity{}, err
	}
	e.EmailVerified = ev == 1
	if last.Valid {
		t := last.Time.UTC()
		e.LastLoginAt = &t
	}
	e.CreatedAt = e.CreatedAt.UTC()
	return e, nil
}

// CreateExternalState seals the PKCE verifier and stores a state row keyed by
// the SHA-256 of the raw state token. Expired rows are swept on write.
func (m *Mysql) CreateExternalState(ctx context.Context, stateHash, plugin, provider, intent string, uid int64, verifier, nextPath string, expires time.Time) error {
	now := m.now().UTC()
	_, _ = m.db.ExecContext(ctx, `DELETE FROM external_login_states WHERE expires_at < ?`, now.Add(-time.Hour))
	enc, err := sealSecret(m.accountSecrets, verifier)
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx,
		`INSERT INTO external_login_states
		 (state_hash, plugin, provider, intent, uid, verifier_enc, next_path, expires_at, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		stateHash, plugin, provider, intent, uid, enc, nextPath, expires.UTC(), now)
	return err
}

// ConsumeExternalState loads and deletes a state row in one transaction, so a
// concurrent callback can win only once. Missing, already-consumed or expired
// rows answer ok=false (expired rows are still removed).
func (m *Mysql) ConsumeExternalState(ctx context.Context, stateHash string, now time.Time) (ExternalLoginState, bool, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ExternalLoginState{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var st ExternalLoginState
	var enc string
	var exp time.Time
	err = tx.QueryRowContext(ctx,
		`SELECT plugin, provider, intent, uid, verifier_enc, next_path, expires_at
		 FROM external_login_states WHERE state_hash = ?`, stateHash).
		Scan(&st.Plugin, &st.Provider, &st.Intent, &st.UID, &enc, &st.NextPath, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return ExternalLoginState{}, false, nil
	}
	if err != nil {
		return ExternalLoginState{}, false, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM external_login_states WHERE state_hash = ?`, stateHash)
	if err != nil {
		return ExternalLoginState{}, false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ExternalLoginState{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return ExternalLoginState{}, false, err
	}
	if !now.Before(exp) {
		return ExternalLoginState{}, false, nil
	}
	plain, err := openSecret(m.accountSecrets, enc)
	if err != nil {
		return ExternalLoginState{}, false, err
	}
	st.Verifier = plain
	st.ExpiresAt = exp.UTC()
	return st, true, nil
}

// ExternalIdentityBySubject finds the binding for (plugin, provider, subject).
func (m *Mysql) ExternalIdentityBySubject(ctx context.Context, plugin, provider, subject string) (ExternalIdentity, bool, error) {
	row := m.db.QueryRowContext(ctx,
		`SELECT `+externalIdentityCols+` FROM external_identities WHERE plugin = ? AND provider = ? AND subject = ?`,
		plugin, provider, subject)
	e, err := scanExternalIdentity(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ExternalIdentity{}, false, nil
	}
	if err != nil {
		return ExternalIdentity{}, false, err
	}
	return e, true, nil
}

// IdentitiesByUser lists every binding of one account, oldest first.
func (m *Mysql) IdentitiesByUser(ctx context.Context, uid int64) ([]ExternalIdentity, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT `+externalIdentityCols+` FROM external_identities WHERE uid = ? ORDER BY id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ExternalIdentity, 0)
	for rows.Next() {
		e, err := scanExternalIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountIdentitiesByUser counts the account's bindings.
func (m *Mysql) CountIdentitiesByUser(ctx context.Context, uid int64) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM external_identities WHERE uid = ?`, uid).Scan(&n)
	return n, err
}

// InsertExternalIdentity adds one binding. A duplicate (plugin, provider,
// subject) maps to ErrDuplicate.
func (m *Mysql) InsertExternalIdentity(ctx context.Context, e ExternalIdentity) (int64, error) {
	ev := 0
	if e.EmailVerified {
		ev = 1
	}
	id, err := m.db.InsertReturningID(ctx,
		`INSERT INTO external_identities
		 (uid, plugin, provider, subject, email, email_verified, display_name, created_at, last_login_at)
		 VALUES (?,?,?,?,?,?,?,?,NULL)`,
		e.UID, e.Plugin, e.Provider, e.Subject, e.Email, ev, e.DisplayName, m.now().UTC())
	if err != nil {
		if isDupKey(err) {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return id, nil
}

// CreateExternalUserWithIdentity creates a passwordless user (password_algo
// 'none') and its first external identity in one transaction. Duplicate
// email/nickname or subject maps to ErrDuplicate.
func (m *Mysql) CreateExternalUserWithIdentity(ctx context.Context, email, nickname string, playerLimit int, ip string, ident ExternalIdentity) (uid, identID int64, err error) {
	now := m.now().UTC()
	ev := 0
	if ident.EmailVerified {
		ev = 1
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	uid, err = tx.InsertReturningID(ctx,
		`INSERT INTO users
		 (email, nickname, password, password_algo, player_limit, email_verified, can_join_server, permission, ip, created_at, updated_at)
		 VALUES (?,?,?,'none',?,?,1,0,?,?,?)`,
		nullableStr(email), nickname, "", playerLimit, ev, nullableStr(ip), now, now)
	if err != nil {
		if isDupKey(err) {
			return 0, 0, ErrDuplicate
		}
		return 0, 0, err
	}
	identID, err = tx.InsertReturningID(ctx,
		`INSERT INTO external_identities
		 (uid, plugin, provider, subject, email, email_verified, display_name, created_at, last_login_at)
		 VALUES (?,?,?,?,?,?,?,?,NULL)`,
		uid, ident.Plugin, ident.Provider, ident.Subject, ident.Email, ev, ident.DisplayName, now)
	if err != nil {
		if isDupKey(err) {
			return 0, 0, ErrDuplicate
		}
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return uid, identID, nil
}

// DeleteExternalIdentity removes one binding owned by uid in a transaction,
// refusing when it is the account's only way to sign in. ErrNotFound means no
// such binding for this user; ErrLastLoginMethod means the account would be
// locked out.
func (m *Mysql) DeleteExternalIdentity(ctx context.Context, uid, id int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var one int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM external_identities WHERE id = ? AND uid = ?`, id, uid).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var others int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM external_identities WHERE uid = ? AND id <> ?`, uid, id).Scan(&others); err != nil {
		return err
	}
	var passkeys int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_passkeys WHERE uid = ?`, uid).Scan(&passkeys); err != nil {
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
	if algo == "none" && others == 0 && passkeys == 0 {
		return ErrLastLoginMethod
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM external_identities WHERE id = ? AND uid = ?`, id, uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}

// TouchExternalLogin records the last successful external sign-in.
func (m *Mysql) TouchExternalLogin(ctx context.Context, id int64, now time.Time) error {
	res, err := m.db.ExecContext(ctx,
		`UPDATE external_identities SET last_login_at = ? WHERE id = ?`, now.UTC(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteExternalLoginByPlugin removes every binding and pending state owned by
// a plugin in one transaction (uninstall cleanup).
func (m *Mysql) DeleteExternalLoginByPlugin(ctx context.Context, plugin string) (identities, states int64, err error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM external_identities WHERE plugin = ?`, plugin)
	if err != nil {
		return 0, 0, err
	}
	identities, _ = res.RowsAffected()
	res, err = tx.ExecContext(ctx, `DELETE FROM external_login_states WHERE plugin = ?`, plugin)
	if err != nil {
		return 0, 0, err
	}
	states, _ = res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return identities, states, nil
}

// PurgeExpiredExternalLoginStates removes state rows past expiry (janitor).
func (m *Mysql) PurgeExpiredExternalLoginStates(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM external_login_states WHERE expires_at < ?`, m.now().UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PurgeExpiredLoginChallenges removes two-factor challenges past expiry with
// the same one-hour grace CreateLoginChallenge applies (janitor).
func (m *Mysql) PurgeExpiredLoginChallenges(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM login_challenges WHERE expires_at < ?`, m.now().UTC().Add(-time.Hour))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
