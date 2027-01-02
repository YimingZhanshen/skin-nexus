package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/ygg"
)

// Admin player management (B3 管理面板对齐, 2026-10-24): list / rename /
// owner change / texture swap / delete. Follows user_admin.go precedent.

// AdminPlayers returns a page of players with owner nickname, UUID and
// texture hashes (hash -> frontend builds /thumbnails from /textures/<hash>).
// q (optional) matches player name, owner nickname, or exact owner uid when
// numeric. uidFilter > 0 narrows to one owner (texture picker support).
func (m *Mysql) AdminPlayers(ctx context.Context, q string, uidFilter int64, page, size int) ([]map[string]interface{}, int, error) {
	size = listSize(size)
	q = strings.TrimSpace(q)
	where := ""
	var args []interface{}
	if uidFilter > 0 {
		where += " AND p.uid = ?"
		args = append(args, uidFilter)
	}
	if q != "" {
		ci := m.db.Dialect()
		// The clause opens here and closes after the optional uid term below.
		where += " AND (" + ci.CIContains("p.name") + " OR " + ci.CIContains("usr.nickname")
		like := dialect.LikeContains(q)
		args = append(args, like, like)
		if uidFilter == 0 {
			// numeric q also matches the owner uid exactly (blessing 列表习惯)
			where += " OR p.uid = ?"
			if uid, err := strconv.ParseInt(q, 10, 64); err == nil {
				args = append(args, uid)
			} else {
				args = append(args, -1) // non-numeric: never matches
			}
		}
		where += ")"
	}
	from := ` FROM players p
	  LEFT JOIN users usr ON usr.id = p.uid
	  LEFT JOIN uuid_map u ON u.player_id = p.id
	  LEFT JOIN textures ts ON ts.id = p.tid_skin
	  LEFT JOIN textures tc ON tc.id = p.tid_cape
	  WHERE 1=1` + where
	// COUNT(DISTINCT p.id): the identity joins are 1:1 in practice but the
	// count must never drift if a legacy uuid_map anomaly duplicates a row.
	var total int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT p.id)`+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT p.id, p.uid, p.name, COALESCE(u.uuid,''),
		        COALESCE(ts.hash,''), COALESCE(tc.hash,''), COALESCE(usr.nickname,''), p.updated_at`+
			from+` ORDER BY p.id DESC LIMIT ? OFFSET ?`,
		append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []map[string]interface{}
	for rows.Next() {
		var pid, uid int64
		var name, uuid, skinHash, capeHash, ownerNick string
		var updated time.Time
		if err := rows.Scan(&pid, &uid, &name, &uuid, &skinHash, &capeHash, &ownerNick, &updated); err != nil {
			return nil, 0, err
		}
		out = append(out, map[string]interface{}{
			"id": pid, "uid": uid, "name": name, "uuid": uuid,
			"skinHash": skinHash, "capeHash": capeHash,
			"ownerNickname": ownerNick, "updatedAt": updated.Format(time.RFC3339),
		})
	}
	return out, total, rows.Err()
}

// AdminRenamePlayer renames a character. UUID ZERO-DRIFT RULE (铁律 2): the
// uuid_map row's uuid column is NEVER recomputed — only the name column
// (its PK) follows, keeping the identity stable across renames. A name
// collision on either table → ErrDuplicate (rolled back as one tx).
func (m *Mysql) AdminRenamePlayer(ctx context.Context, pid int64, newName string) error {
	_, err := m.renamePlayer(ctx, pid, 0, nil, newName)
	return err
}

// RenameOwnedPlayer serializes with account deletion and rechecks the owner
// seen by the caller before guards or validation ran.
func (m *Mysql) RenameOwnedPlayer(ctx context.Context, pid, uid int64, newName string) error {
	if uid <= 0 {
		return ErrNotFound
	}
	_, err := m.renamePlayer(ctx, pid, uid, nil, newName)
	return err
}

var ErrPlayerUUIDDrift = errors.New("store: UUID changed during rename")
var ErrPlayerNameChanged = errors.New("store: player name changed before rename")

type PlayerRename struct {
	PreviousName string
	Player       ygg.Player
}

// RenameOwnedPlayerReturningProfile returns one committed snapshot for the
// response, audit and Union. A concurrent remap is allowed. Changing the
// old name invalidates the approval, even on case-insensitive databases.
func (m *Mysql) RenameOwnedPlayerReturningProfile(ctx context.Context, pid, uid int64, expectedOldName, newName string) (PlayerRename, error) {
	if uid <= 0 {
		return PlayerRename{}, ErrNotFound
	}
	return m.renamePlayer(ctx, pid, uid, &expectedOldName, newName)
}

func (m *Mysql) renamePlayer(ctx context.Context, pid, owner int64, expectedOldName *string, newName string) (PlayerRename, error) {
	var result PlayerRename
	err := m.identityTx(ctx, func(tx *dbx.Tx) error {
		return m.renamePlayerTx(ctx, tx, pid, owner, expectedOldName, newName, &result)
	})
	if err != nil {
		return PlayerRename{}, err
	}
	return result, nil
}

func (m *Mysql) renamePlayerTx(ctx context.Context, tx *dbx.Tx, pid, owner int64, expectedOldName *string, newName string, result *PlayerRename) error {
	if owner != 0 {
		if err := lockUser(ctx, tx, owner); err != nil {
			return err
		}
	}
	var uid int64
	err := tx.QueryRowContext(ctx, "SELECT uid,name FROM players WHERE id=?"+tx.Engine().LockSQL(), pid).Scan(&uid, &result.PreviousName)
	if errors.Is(err, sql.ErrNoRows) || err == nil && owner != 0 && uid != owner {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if expectedOldName != nil && result.PreviousName != *expectedOldName {
		return ErrPlayerNameChanged
	}
	mappings, err := lockPlayerMappings(ctx, tx, []int64{pid})
	if err != nil {
		return err
	}
	// players.updated_at must be written here: only MySQL refreshes it via
	// ON UPDATE CURRENT_TIMESTAMP, so without an explicit column the panel's
	// updatedAt goes stale on PG/SQLite (store portability, W0 scan A1).
	if _, err := tx.ExecContext(ctx,
		`UPDATE players SET name = ?, updated_at = ? WHERE id = ?`, newName, m.now(), pid); err != nil {
		if isDupKey(err) {
			return ErrDuplicate
		}
		return err
	}
	// uuid stays untouched (SELECT-verified in the integration test):
	if _, err := tx.ExecContext(ctx,
		`UPDATE uuid_map SET name = ? WHERE player_id = ?`, newName, pid); err != nil {
		if isDupKey(err) {
			return ErrDuplicate
		}
		return err
	}
	// Rename invalidation (B5.1, upstream OnPlayerRenamed.php:18 +
	// AccessToken.php:145-149 parity): tokens issued BEFORE the rename go
	// 暂时失效 — squeeze their expires_at to the rename moment instead of
	// invalidating. Upstream rejects validate/join for pre-rename tokens but
	// keeps refresh alive (isRefreshable skips the rename check); a plain
	// invalidated=1 would kill refresh too and force full re-logins, so the
	// soft-expiry squeeze is the faithful equivalent. Tokens with no
	// selected profile are untouched (upstream keys on selectedProfile).
	// Only shortens, never revives: expires_at > now is required in WHERE.
	now := time.Now()
	if _, err := tx.ExecContext(ctx,
		`UPDATE ygg_tokens SET expires_at = ?
		 WHERE selected_pid = ? AND created_at < ? AND expires_at > ?`,
		now, pid, now, now); err != nil {
		return err
	}
	result.Player, err = scanPlayerRow(tx.QueryRowContext(ctx, playerSelect+" WHERE p.id=?", pid))
	if err != nil {
		return err
	}
	// Check zero drift while the locks are held. A later remap cannot
	// invalidate an already committed rename or change its notification.
	var uuid string
	if len(mappings) > 0 {
		uuid = mappings[0].uuid
	}
	if result.Player.UUID != uuid {
		return ErrPlayerUUIDDrift
	}
	if uuid != "" {
		m.reserveProfiles(ctx, uuid)
	}
	return nil
}

// AllProfileUUIDs returns every (uuid, name) pair for the union roster push
// (B5.3 Sync button). Empty-uuid rows (no uuid_map entry) are skipped — the
// hub identifies profiles by uuid.
func (m *Mysql) AllProfileUUIDs(ctx context.Context) (map[string]string, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT u.uuid, p.name FROM players p JOIN uuid_map u ON u.player_id = p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var uuid, name string
		if err := rows.Scan(&uuid, &name); err != nil {
			return nil, err
		}
		out[uuid] = name
	}
	return out, rows.Err()
}

// AdminSetPlayerOwner locks the new account before moving the player.
// The caller (adminapi) also revokes the OLD owner's ygg
// tokens (hygiene: their launcher profile selection pointed here).
func (m *Mysql) AdminSetPlayerOwner(ctx context.Context, pid, uid int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockUser(ctx, tx, uid); err != nil {
		return err
	}
	if err := lockPlayer(ctx, tx, pid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET uid = ?, updated_at = ? WHERE id = ?`, uid, m.now(), pid); err != nil {
		return err
	}
	return tx.Commit()
}

func lockPlayer(ctx context.Context, tx *dbx.Tx, pid int64) error {
	var one int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM players WHERE id=?"+tx.Engine().LockSQL(), pid).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// AdminDeletePlayer removes a character and its uuid_map identity in one
// transaction. Texture rows are KEPT (shared-library semantics, same as
// DeleteUser). Legacy ygg tokens whose profile selection pointed here are
// detached (selected_pid -> NULL); OIDC access/refresh grants bound to the
// deleted profile are revoked in the same transaction. A detached OIDC grant
// used to stay usable and let the launcher pick another owned profile with the
// same token, or refresh into a re-bound one. Returns the (uuid, name) pair
// captured BEFORE deletion for the best-effort union hub announcement.
func (m *Mysql) AdminDeletePlayer(ctx context.Context, pid int64) (uuid, name string, err error) {
	return m.deletePlayer(ctx, pid, 0)
}

// DeleteOwnedPlayer hides missing and transferred players alike. Only the
// explicit administrative operation can omit the owner constraint.
func (m *Mysql) DeleteOwnedPlayer(ctx context.Context, pid, uid int64) (string, string, error) {
	if uid <= 0 {
		return "", "", ErrNotFound
	}
	return m.deletePlayer(ctx, pid, uid)
}

func (m *Mysql) deletePlayer(ctx context.Context, pid, owner int64) (string, string, error) {
	var uuid, name string
	err := m.identityTx(ctx, func(tx *dbx.Tx) error {
		var err error
		uuid, name, err = deletePlayerTx(ctx, tx, pid, owner)
		if err == nil && uuid != "" {
			m.reserveProfiles(ctx, uuid)
		}
		return err
	})
	if err != nil {
		return "", "", err
	}
	return uuid, name, nil
}

func deletePlayerTx(ctx context.Context, tx *dbx.Tx, pid, owner int64) (string, string, error) {
	var uid int64
	var name string
	err := tx.QueryRowContext(ctx, "SELECT uid,name FROM players WHERE id=?"+tx.Engine().LockSQL(), pid).Scan(&uid, &name)
	if errors.Is(err, sql.ErrNoRows) || err == nil && owner != 0 && uid != owner {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	retired, err := deletePlayerMappings(ctx, tx, map[int64]string{pid: name})
	if err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE ygg_tokens SET selected_pid = NULL WHERE selected_pid = ?`, pid); err != nil {
		return "", "", err
	}
	// OIDC grants carry their own profile selection (audit #1): a token bound
	// to the deleted character must stop working instead of lingering with a
	// dangling/NULL selection that could join or re-bind to another profile
	// (#19/#23). Access and refresh are revoked together in this transaction.
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE oidc_access_tokens SET revoked_at = ? WHERE selected_pid = ? AND revoked_at IS NULL`,
		now, pid); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE oidc_refresh_tokens SET revoked = 1 WHERE selected_pid = ? AND revoked = 0`,
		pid); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM players WHERE id = ?`, pid); err != nil {
		return "", "", err
	}
	var uuid string
	if len(retired) > 0 {
		uuid = retired[0][0]
	}
	return uuid, name, nil
}
