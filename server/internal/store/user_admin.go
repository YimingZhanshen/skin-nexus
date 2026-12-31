package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"skin-nexus/server/internal/dbx"
)

// Admin user management (P1 管理面余项, 2026-10-23).

// AdminSetPassword overwrites a user's hash (argon2id) — admin reset path.
// The caller (adminapi) fires credential-change side effects (ygg + OIDC
// revocation) like the self-service change does.
func (m *Mysql) AdminSetPassword(ctx context.Context, uid int64, hash string) error {
	res, err := m.db.ExecContext(ctx,
		`UPDATE users SET password = ?, password_algo = 'argon2id' WHERE id = ?`, hash, uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// row exists with identical hash → still success (changed-rows)
		var one int
		if err := m.db.QueryRowContext(ctx, `SELECT id FROM users WHERE id = ?`, uid).Scan(&one); err != nil {
			return ErrNotFound
		}
	}
	return nil
}

// DeleteUser removes a user and every credential/session row that would let
// the account keep working, in one transaction.
//
// Lock the user first, then players before their uuid_map, credentials
// and closet entries. The user row is removed last.
//
//	web_sessions / ygg_tokens / oidc refresh+access / user_closet /
//	user_totp / user_backup_codes / login_challenges / external identities /
//	passkeys / uuid_map of their players / players / the users row last.
//
// textures.uid (uploaded library files) and audit_log.actor_uid are
// deliberately KEPT — shared-library + audit-history semantics (legacy had
// no cascades either; orphan visibility beats silent data loss).
// ygg_join_sessions has no uid column (120s TTL, unusable once tokens die).
func (m *Mysql) DeleteUser(ctx context.Context, uid int64) error {
	_, err := m.DeleteUserReturningProfiles(ctx, uid)
	return err
}

// DeleteUserReturningProfiles captures the Union retirements at deletion,
// excluding transfers and including any remap that committed first.
func (m *Mysql) DeleteUserReturningProfiles(ctx context.Context, uid int64) ([][2]string, error) {
	var retired [][2]string
	err := m.identityTx(ctx, func(tx *dbx.Tx) error {
		if err := deleteUserTx(ctx, tx, uid, &retired); err != nil {
			return err
		}
		keys := make([]string, len(retired))
		for i, p := range retired {
			keys[i] = p[0]
		}
		m.reserveProfiles(ctx, keys...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return retired, nil
}

func deleteUserTx(ctx context.Context, tx *dbx.Tx, uid int64, retired *[][2]string) error {
	if err := lockUser(ctx, tx, uid); err != nil {
		return err
	}
	// A rename of a later player can need the first player's unique name.
	// Finish locking the entire set before removing any index entries.
	var locked []int64
	names := make(map[int64]string)
	if err := visitReferences(ctx, tx, "SELECT id FROM players WHERE uid=?", func(pid int64) error {
		var name string
		err := tx.QueryRowContext(ctx, "SELECT name FROM players WHERE id=? AND uid=?"+tx.Engine().LockSQL(), pid, uid).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		locked = append(locked, pid)
		names[pid] = name
		return nil
	}, uid); err != nil {
		return err
	}
	profiles, err := deletePlayerMappings(ctx, tx, names)
	if err != nil {
		return err
	}
	if retired != nil {
		*retired = profiles
	}
	for _, pid := range locked {
		if _, err := tx.ExecContext(ctx, "DELETE FROM players WHERE id=?", pid); err != nil {
			return err
		}
	}
	if err := clearClosetRefs(ctx, tx, "user_uid", uid); err != nil {
		return err
	}
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM web_sessions WHERE user_id = ?`, []any{uid}},
		{`DELETE FROM ygg_tokens WHERE user_id = ?`, []any{uid}},
		{`DELETE FROM oidc_refresh_tokens WHERE uid = ?`, []any{uid}},
		{`DELETE FROM oidc_access_tokens WHERE uid = ?`, []any{uid}},
		// review P2: device grants and pending auth requests also carry user
		// state and can still walk into token issuance after deletion.
		{`DELETE FROM oidc_device_auth WHERE uid = ?`, []any{uid}},
		// subject stores the numeric uid as text; bind the string form so no
		// engine-specific CAST(int AS CHAR) is needed (PostgreSQL/SQLite reject
		// that spelling and compare text to an integer otherwise).
		{`DELETE FROM oidc_auth_requests WHERE subject = ?`, []any{strconv.FormatInt(uid, 10)}},
		{`DELETE FROM user_totp WHERE uid = ?`, []any{uid}},
		{`DELETE FROM user_backup_codes WHERE uid = ?`, []any{uid}},
		{`DELETE FROM login_challenges WHERE uid = ?`, []any{uid}},
		{`DELETE FROM external_identities WHERE uid = ?`, []any{uid}},
		{`DELETE FROM external_login_states WHERE uid = ?`, []any{uid}},
		{`DELETE FROM user_passkeys WHERE uid = ?`, []any{uid}},
		{`DELETE FROM passkey_ceremonies WHERE uid = ?`, []any{uid}},
		{`DELETE FROM users WHERE id = ?`, []any{uid}},
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s.q, s.args...); err != nil {
			return err
		}
	}
	return nil
}
