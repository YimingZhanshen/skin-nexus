package store

import (
	"context"
	"crypto/md5" //nolint:gosec // legacy-compatible UUID derivation
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"skin-nexus/server/internal/avatargen"
	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
	"strings"
	"time"
)

// ---- registration & web sessions ----

// CreateUser registers a user. passwordHash is already modern PHC. ip is the
// registrant address (blessing records it per-account for the regs_per_ip
// cap; empty = unknown, never counted).
func (m *Mysql) CreateUser(ctx context.Context, email, nickname, passwordHash string, playerLimit int, ip string) (int64, error) {
	return m.createUser(ctx, email, nickname, passwordHash, playerLimit, 0, ip)
}

// CreateUserAdmin registers the install-wizard bootstrap account as the
// SUPER_ADMIN (permission = 2). The admin panel needs >0 and plugin
// install/market operations require exactly 2; creating only permission=1
// left a fresh site unable to install its first plugin.
func (m *Mysql) CreateUserAdmin(ctx context.Context, email, nickname, passwordHash string, playerLimit int) (int64, error) {
	return m.createUser(ctx, email, nickname, passwordHash, playerLimit, 2, "")
}

// EnsureSuperAdmin is a one-time upgrade for sites created before the wizard
// wrote permission=2: if no super admin exists, promote the oldest legacy
// admin (permission=1). Idempotent; returns the promoted uid when changed.
func (m *Mysql) EnsureSuperAdmin(ctx context.Context) (int64, bool, error) {
	var n int
	if err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE permission >= 2`).Scan(&n); err != nil {
		return 0, false, err
	}
	if n > 0 {
		return 0, false, nil
	}
	var uid int64
	err := m.db.QueryRowContext(ctx,
		`SELECT id FROM users WHERE permission = 1 ORDER BY id LIMIT 1`).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	res, err := m.db.ExecContext(ctx,
		`UPDATE users SET permission = 2 WHERE id = ? AND permission = 1`, uid)
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, false, nil
	}
	return uid, true, nil
}

func (m *Mysql) createUser(ctx context.Context, email, nickname, passwordHash string, playerLimit, permission int, ip string) (int64, error) {
	return insertUser(ctx, m.db, email, nickname, passwordHash, playerLimit, permission, ip, m.now().UTC())
}

// NicknameTaken says which half of the (nickname, email) pair a rejected
// registration collided with: the unique index does not tell, and answering
// "昵称或邮箱已被占用" sends the player trying both. The case folding matches
// UserByIdentifier, so the name that would log in is the name reported taken.
func (m *Mysql) NicknameTaken(ctx context.Context, nickname string) (bool, error) {
	var one int
	err := m.db.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE `+m.db.Dialect().CIEquals("nickname")+` LIMIT 1`, nickname).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CreateSession stores an opaque web session token. The column holds
// hex(sha256(token)) — see digest.go — because a dumped sessions table must not
// be a list of working logins.
func (m *Mysql) CreateSession(ctx context.Context, token string, uid int64, expires time.Time) error {
	_, err := m.db.ExecContext(ctx,
		`INSERT INTO web_sessions (token, user_id, expires_at) VALUES (?,?,?)`, credentialDigest(token), uid, expires)
	return err
}

// SessionUser resolves a live session to a non-banned user (nil-safe:
// ErrNotFound if invalid, expired, orphaned or belonging to a banned account).
func (m *Mysql) SessionUser(ctx context.Context, token string) (int64, error) {
	var uid int64
	err := m.db.QueryRowContext(ctx,
		`SELECT ws.user_id
		 FROM web_sessions ws
		 JOIN users u ON u.id = ws.user_id
		 WHERE ws.token = ? AND ws.expires_at > ? AND u.permission >= 0`, credentialDigest(token), m.now().UTC()).
		Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return uid, err
}

func (m *Mysql) DeleteSession(ctx context.Context, token string) error {
	_, err := m.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token = ?`, credentialDigest(token))
	return err
}

// DeleteUserSessionsExcept purges a user's other web sessions (password
// change hygiene: the caller's own session survives, stolen ones do not).
func (m *Mysql) DeleteUserSessionsExcept(ctx context.Context, uid int64, keepToken string) error {
	_, err := m.db.ExecContext(ctx,
		`DELETE FROM web_sessions WHERE user_id = ? AND token <> ?`, uid, credentialDigest(keepToken))
	return err
}

// RehashPassword updates to modern digest after successful legacy login.
// Guarded on still-legacy algo so a concurrent password change cannot be
// clobbered with a rehash of the OLD password (review P3 lost-update race).
// Deliberately NOT used by the password-change flow — that must always write.
func (m *Mysql) RehashPassword(ctx context.Context, uid int64, newHash string) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET password = ?, password_algo = 'argon2id' WHERE id = ? AND password_algo LIKE 'legacy%'`,
		newHash, uid)
	return err
}

// SetPasswordHash writes a new credential UNCONDITIONALLY (self-service
// password change). Chain-trace P0 (2026-10-23): the change flow once reused
// the legacy-guarded RehashPassword — for argon2id users the UPDATE silently
// matched zero rows (password unchanged!) while every token was still
// revoked, turning "change password to stop a leak" into an amplifier.
func (m *Mysql) SetPasswordHash(ctx context.Context, uid int64, newHash string) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET password = ?, password_algo = 'argon2id' WHERE id = ?`,
		newHash, uid)
	return err
}

// UserPasswordAlgo exposes the password algorithm marker (for lazy rehash
// decisions in webapi after a successful verify).
func (m *Mysql) UserPasswordAlgo(ctx context.Context, uid int64) (string, error) {
	var algo string
	err := m.db.QueryRowContext(ctx, `SELECT password_algo FROM users WHERE id = ?`, uid).Scan(&algo)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return algo, err
}

// UserPlayerLimit returns the per-user character limit for display. Creation
// checks the current limit again under the user lock.
func (m *Mysql) UserPlayerLimit(ctx context.Context, uid int64) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx,
		`SELECT player_limit FROM users WHERE id = ?`, uid).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// UserPermission returns the legacy blessing permission column
// (0 = normal, >0 = admin, -1 = banned). Powers the session-based admin
// panel gate (blessing parity) and the /api/v1/me `permission` field.
func (m *Mysql) UserPermission(ctx context.Context, uid int64) (int, error) {
	var p int
	err := m.db.QueryRowContext(ctx,
		`SELECT permission FROM users WHERE id = ?`, uid).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

// WeakHashCount powers the 「弱哈希余量」 dashboard.
func (m *Mysql) WeakHashCount(ctx context.Context) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE password_algo LIKE 'legacy%'`).Scan(&n)
	return n, err
}

// ---- textures ----

// ErrDuplicate surfaces a unique-key collision (uq_users_email /
// uq_users_nickname) from the admin inline-edit updates; handlers map it
// to HTTP 409.
var ErrDuplicate = errors.New("store: duplicate key")

// UpdateUserEmail sets a user's email ("" clears to NULL). Duplicate
// collision → ErrDuplicate.
func (m *Mysql) UpdateUserEmail(ctx context.Context, uid int64, email string) error {
	// Changing the address clears the verified flag: a verified mailbox is no
	// longer evidence that the *current* one is reachable. When the value is
	// unchanged the flag survives, so a no-op edit cannot lock a player out.
	// The email_verified assignment comes FIRST and reads `email` from the OLD
	// row: MySQL evaluates SET left-to-right (later assignments see already-
	// updated columns, so `email` is still old here), and PostgreSQL/SQLite
	// always evaluate every right-hand side against the old row — all three
	// therefore compare the pre-update email with the incoming value.
	value := nullableStr(email)
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET email_verified = CASE WHEN `+m.db.Dialect().NullSafeEq("email", "?")+` THEN email_verified ELSE 0 END, email = ?
		 WHERE id = ?`,
		value, value, uid)
	if isDupKey(err) {
		return ErrDuplicate
	}
	if err == nil {
		_ = m.InvalidateEmailVerifyTokens(ctx, uid)
	}
	return err
}

// UpdateUserNickname sets a user's nickname (admin inline edit, B2). The
// column is NOT NULL + unique — empty input must be rejected by the caller.
// Duplicate collision → ErrDuplicate.
func (m *Mysql) UpdateUserNickname(ctx context.Context, uid int64, nickname string) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET nickname = ? WHERE id = ?`, nickname, uid)
	if isDupKey(err) {
		return ErrDuplicate
	}
	return err
}

// SetEmailVerified flips the email_verified flag (0/1).
func (m *Mysql) SetEmailVerified(ctx context.Context, uid int64, verified bool) error {
	v := 0
	if verified {
		v = 1
	}
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET email_verified = ? WHERE id = ?`, v, uid)
	return err
}

// SetUserPermission writes the legacy blessing permission column
// (-1 banned / 0 normal / 1 admin / 2 super-admin). Guard logic (who may
// change whom) lives in the adminapi handler — this is the raw write.
func (m *Mysql) SetUserPermission(ctx context.Context, uid int64, perm int) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE users SET permission = ? WHERE id = ?`, perm, uid)
	return err
}

// ---- textures ----

// AddTexture inserts a public texture record and returns its id. The
// public_dedupe unique key rejects concurrent duplicate content.
func (m *Mysql) AddTexture(ctx context.Context, uid int64, typ, hash, model string, meta TextureMeta) (int64, error) {
	tid, err := m.db.InsertReturningID(ctx,
		`INSERT INTO textures (uid, type, hash, model, description, detail_md, source, source_url, public_dedupe)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		uid, typ, hash, nullableStr(model), nullableStr(meta.Description),
		nullableStr(meta.DetailMD), meta.Source, nullableStr(meta.SourceURL), typ+":"+hash)
	if err != nil {
		if isDupKey(err) {
			return 0, ErrDuplicatePublic
		}
		return 0, err
	}
	return tid, nil
}

// AddTexturePrivate inserts a library import as a private copy (no file copy;
// the content-addressed blob already exists). public_dedupe stays NULL, so
// private copies may coexist with a public row.
func (m *Mysql) AddTexturePrivate(ctx context.Context, uid int64, typ, hash, model string, meta TextureMeta) (int64, error) {
	tid, err := m.db.InsertReturningID(ctx,
		`INSERT INTO textures (uid, type, hash, model, description, detail_md, source, source_url, public, public_dedupe)
		 VALUES (?,?,?,?,?,?,?,?,0,NULL)`,
		uid, typ, hash, nullableStr(model), nullableStr(meta.Description),
		nullableStr(meta.DetailMD), meta.Source, nullableStr(meta.SourceURL))
	if err != nil {
		return 0, err
	}
	return tid, nil
}

// TextureByOwnerHash returns one of the user's textures with the same content
// hash and type; upload/import use it for retry idempotency.
func (m *Mysql) TextureByOwnerHash(ctx context.Context, uid int64, typ, hash string) (TextureRow, bool, error) {
	var row TextureRow
	err := m.db.QueryRowContext(ctx,
		`SELECT id, type, hash, COALESCE(model,''), COALESCE(description,''),
		         COALESCE(detail_md,''), COALESCE(source,''), COALESCE(source_url,''), upload_at
		   FROM textures WHERE uid = ? AND type = ? AND hash = ? ORDER BY id LIMIT 1`,
		uid, typ, hash).Scan(&row.ID, &row.Type, &row.Hash, &row.Model, &row.Description,
		&row.DetailMD, &row.Source, &row.SourceURL, &row.UploadAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TextureRow{}, false, nil
	}
	if err != nil {
		return TextureRow{}, false, err
	}
	return row, true, nil
}

// PublicTextureByHash returns a public texture with the same content hash
// and type. Private rows are never returned, so callers cannot probe other
// users' private libraries.
func (m *Mysql) PublicTextureByHash(ctx context.Context, typ, hash string) (TextureRow, bool, error) {
	var row TextureRow
	err := m.db.QueryRowContext(ctx,
		`SELECT id, type, hash, COALESCE(model,''), COALESCE(description,''),
		         COALESCE(detail_md,''), COALESCE(source,''), COALESCE(source_url,''), upload_at
		   FROM textures WHERE public = 1 AND type = ? AND hash = ? ORDER BY id LIMIT 1`,
		typ, hash).Scan(&row.ID, &row.Type, &row.Hash, &row.Model, &row.Description,
		&row.DetailMD, &row.Source, &row.SourceURL, &row.UploadAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TextureRow{}, false, nil
	}
	if err != nil {
		return TextureRow{}, false, err
	}
	return row, true, nil
}

// TextureIsPublic reports a texture's visibility by id (upload reuse check).
func (m *Mysql) TextureIsPublic(ctx context.Context, tid int64) (bool, error) {
	var pub bool
	err := m.db.QueryRowContext(ctx, `SELECT public FROM textures WHERE id = ?`, tid).Scan(&pub)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return pub, err
}

// TextureIsPublicByHash reports whether any row with this content hash is
// public (a private copy must not be enumerable through previews).
func (m *Mysql) TextureIsPublicByHash(ctx context.Context, hash string) (bool, error) {
	var pub bool
	err := m.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(public),0) FROM textures WHERE hash = ?`, hash).Scan(&pub)
	return pub, err
}

// TextureHashVisibility answers both halves of the visibility question for a
// content address in one pass: is any row public, and which accounts hold
// private rows. A shared hash can be claimed privately by more than one
// uploader, so "the owner" is a set — a route that authorises by hash has to
// check membership, not a single uid.
func (m *Mysql) TextureHashVisibility(ctx context.Context, hash string) (public bool, privateOwners []int64, err error) {
	rows, err := m.db.QueryContext(ctx, `SELECT public, uid FROM textures WHERE hash = ?`, hash)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pub bool
		var uid int64
		if err := rows.Scan(&pub, &uid); err != nil {
			return false, nil, err
		}
		if pub {
			public = true
			continue
		}
		privateOwners = append(privateOwners, uid)
	}
	return public, privateOwners, rows.Err()
}

// ViolationTombstoned reports whether this content address was hard-deleted while
// carrying a violation verdict. The verdict is the discriminator, not the deletion:
// an owner who removed their own skin must be able to upload it again, and only bytes
// a moderator struck are refused. Callers hold the hash lock, since a delete racing
// the check could move the verdict the answer is based on.
func (m *Mysql) ViolationTombstoned(ctx context.Context, typ, hash string) (bool, error) {
	var struck int
	err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM texture_tombstones
		  WHERE type = ? AND hash = ? AND moderation = 'violation'`,
		typ, hash).Scan(&struck)
	if err != nil {
		return false, err
	}
	return struck > 0, nil
}

// TextureByID returns texture row (for serving raw bytes later).
func (m *Mysql) TextureByHash(ctx context.Context, hash string) (id, uid int64, typ string, err error) {
	err = m.db.QueryRowContext(ctx,
		`SELECT id, uid, type FROM textures WHERE hash = ? LIMIT 1`, hash).
		Scan(&id, &uid, &typ)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// AccountSnapshot projects the account panel in one round trip. In
// particular, counting players does not require their texture joins.
type AccountSnapshot struct {
	ID                                   int64
	Nickname, AvatarHash                 string
	Permission, PlayerLimit, PlayerCount int
}

func (m *Mysql) AccountSummary(ctx context.Context, uid int64) (AccountSnapshot, error) {
	var a AccountSnapshot
	err := m.db.QueryRowContext(ctx, `SELECT u.id,COALESCE(u.nickname,''),u.permission,u.player_limit,COALESCE(t.hash,''),
 (SELECT COUNT(*) FROM players p WHERE p.uid=u.id)
 FROM users u LEFT JOIN textures t ON t.id=u.avatar_tid WHERE u.id=?`, uid).Scan(&a.ID, &a.Nickname, &a.Permission, &a.PlayerLimit, &a.AvatarHash, &a.PlayerCount)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, err
}

// TextureUsagePage reads only the columns needed to sum disk usage.
// Release the connection before the caller stats any files. A zero
// cursor ends a short page without a second empty query.
func (m *Mysql) TextureUsagePage(ctx context.Context, uid, after int64) ([]string, int64, error) {
	const size = 200
	rows, err := m.db.QueryContext(ctx, "SELECT id, hash FROM textures WHERE uid=? AND id>? ORDER BY id LIMIT ?", uid, after, size)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&after, &hash); err != nil {
			return nil, after, err
		}
		hashes = append(hashes, hash)
	}
	if len(hashes) < size {
		after = 0
	}
	return hashes, after, rows.Err()
}

func listSize(n int) int {
	if n <= 0 {
		return 50
	}
	return min(n, 200)
}

// ListTextures returns a user's textures.
func (m *Mysql) ListTextures(ctx context.Context, uid int64) ([]TextureRow, error) {
	return m.queryTextures(ctx,
		`SELECT id, type, hash, COALESCE(model,''), COALESCE(description,''),
		        COALESCE(detail_md,''), COALESCE(source,''), COALESCE(source_url,''), upload_at,
		        EXISTS (SELECT 1 FROM user_closet c WHERE c.user_uid = t.uid AND c.texture_tid = t.id)
		 FROM textures t WHERE t.uid = ? ORDER BY t.id DESC`, uid)
}

// ListTexturesPage returns one page plus the count that matches the same
// filters. An uploader with hundreds of textures used to get every row rendered
// at once, and with no way to find one short of paging through it by hand while
// the library and the closet both already search as you type.
//
// q matches the name or the content address; typ is "skin"/"cape" and anything
// else (including "") means "no type filter" — the caller validates, this stays
// total: the filter cannot turn into an unbounded scan.
func (m *Mysql) ListTexturesPage(ctx context.Context, uid int64, q, typ string, limit, offset int) ([]TextureRow, int64, error) {
	limit, offset = listSize(limit), max(offset, 0)
	where := "WHERE t.uid = ?"
	args := []any{uid}
	if typ == "skin" || typ == "cape" {
		where += " AND t.type = ?"
		args = append(args, typ)
	}
	if q = strings.TrimSpace(q); q != "" {
		like := dialect.LikeContains(q)
		where += " AND (" + dialect.CIContainsSQL("COALESCE(t.description,'')") +
			" OR " + dialect.CIContainsSQL("t.hash") + ")"
		args = append(args, like, like)
	}
	var total int64
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM textures t `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.queryTextures(ctx,
		`SELECT id, type, hash, COALESCE(model,''), COALESCE(description,''),
		        COALESCE(detail_md,''), COALESCE(source,''), COALESCE(source_url,''), upload_at,
		        EXISTS (SELECT 1 FROM user_closet c WHERE c.user_uid = t.uid AND c.texture_tid = t.id)
		 FROM textures t `+where+` ORDER BY t.id DESC LIMIT ? OFFSET ?`,
		append(append([]any{}, args...), limit, offset)...)
	return rows, total, err
}

func (m *Mysql) queryTextures(ctx context.Context, query string, args ...any) ([]TextureRow, error) {
	rows, err := m.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TextureRow
	for rows.Next() {
		var t TextureRow
		if err := rows.Scan(&t.ID, &t.Type, &t.Hash, &t.Model, &t.Description,
			&t.DetailMD, &t.Source, &t.SourceURL, &t.UploadAt, &t.InCloset); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type TextureRow struct {
	ID          int64
	Type        string
	Hash        string
	Model       string
	Description string
	DetailMD    string
	Source      string
	SourceURL   string
	UploadAt    time.Time
	// InCloset marks whether the owner already collected it, so their own list
	// can say so without shipping the whole closet to the browser.
	InCloset bool
}

// TextureMeta carries the user-editable fields written on upload/import.
// Description is the short display name; DetailMD is the long Markdown body.
type TextureMeta struct {
	Description string
	DetailMD    string
	Source      string
	SourceURL   string
}

// TextureOwner returns the owning user id of a texture.
func (m *Mysql) TextureOwner(ctx context.Context, tid int64) (int64, error) {
	var uid int64
	err := m.db.QueryRowContext(ctx, `SELECT uid FROM textures WHERE id = ?`, tid).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return uid, err
}

// TextureType returns a texture's kind ("skin"/"cape"). Avatar needs the
// type gate: legacy TextureController.php:141 aborts 422 unless steve/alex
// (i.e. a skin) — a cape must never become an avatar.
func (m *Mysql) TextureType(ctx context.Context, tid int64) (string, error) {
	var typ string
	err := m.db.QueryRowContext(ctx, `SELECT type FROM textures WHERE id = ?`, tid).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return typ, err
}

// TextureByTID returns a texture's hash, kind and slim flag in one round
// trip — the avatar/preview handlers need all three (hash to open the
// file, type for the cape-422 gate, slim for the arm geometry).
func (m *Mysql) TextureByTID(ctx context.Context, tid int64) (hash, typ string, slim bool, err error) {
	var model sql.NullString
	err = m.db.QueryRowContext(ctx,
		`SELECT hash, type, model FROM textures WHERE id = ?`, tid).
		Scan(&hash, &typ, &model)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	slim = model.Valid && model.String == "slim"
	return
}

// NewestPublicSkin picks the most recent skin the library actually serves, for
// the admin self-check's preview probe. One real row is the point: it exercises
// the file layer and the renderer with actual data, where a built-in sample
// could never fail. ErrNotFound just means the library is still empty.
func (m *Mysql) NewestPublicSkin(ctx context.Context) (hash string, tid int64, slim bool, err error) {
	var model sql.NullString
	err = m.db.QueryRowContext(ctx,
		`SELECT hash, id, model FROM textures
		  WHERE type = 'skin' AND public = 1 AND moderation <> 'violation'
		  ORDER BY id DESC LIMIT 1`).
		Scan(&hash, &tid, &model)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	slim = model.Valid && model.String == "slim"
	return
}

// TextureMetaByHash is TextureByTID keyed by content hash (preview/hash route).
func (m *Mysql) TextureMetaByHash(ctx context.Context, hash string) (typ string, slim bool, err error) {
	var model sql.NullString
	err = m.db.QueryRowContext(ctx,
		`SELECT type, model FROM textures WHERE hash = ? LIMIT 1`, hash).
		Scan(&typ, &model)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	slim = model.Valid && model.String == "slim"
	return
}

// UserAvatarTID returns the tid a user set as avatar (0 = none).
// Legacy users.avatar stores the tid; avatar handler renders it.
func (m *Mysql) UserAvatarTID(ctx context.Context, uid int64) (int64, error) {
	var tid sql.NullInt64
	err := m.db.QueryRowContext(ctx, `SELECT avatar_tid FROM users WHERE id = ?`, uid).Scan(&tid)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if !tid.Valid {
		return 0, nil
	}
	return tid.Int64, nil
}

// PlayerTextureIDs returns current skin/cape texture ids (0 = unset).
func (m *Mysql) PlayerTextureIDs(ctx context.Context, pid int64) (skin, cape int64, err error) {
	var s, c sql.NullInt64
	err = m.db.QueryRowContext(ctx,
		`SELECT tid_skin, tid_cape FROM players WHERE id = ?`, pid).Scan(&s, &c)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return s.Int64, c.Int64, err
}

func (m *Mysql) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (m *Mysql) CountPlayers(ctx context.Context) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM players`).Scan(&n)
	return n, err
}

func (m *Mysql) CountTextures(ctx context.Context) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM textures`).Scan(&n)
	return n, err
}

// AdminUsers returns a page of users with weak-hash marker. q (optional)
// searches email/nickname case-insensitively (LOWER() comparison —
// general_ci column collations fold case the same way). Rows carry
// permission + email_verified for the admin table (B2).
func (m *Mysql) AdminUsers(ctx context.Context, q string, page, size int) ([]map[string]interface{}, int, error) {
	size = listSize(size)
	q = strings.TrimSpace(q)
	where := ""
	var args []interface{}
	if q != "" {
		where = "WHERE " + m.db.Dialect().CIContains("COALESCE(email,'')") + " OR " + m.db.Dialect().CIContains("nickname")
		like := dialect.LikeContains(q)
		args = append(args, like, like)
	}
	var total int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, COALESCE(email,''), nickname, password_algo, player_limit,
		        COALESCE(email_verified,0), COALESCE(permission,0), created_at,
		        COALESCE((SELECT 1 FROM user_totp t WHERE t.uid = users.id AND t.enabled = 1), 0),
		        COALESCE((SELECT COUNT(*) FROM user_passkeys pk WHERE pk.uid = users.id), 0)
		 FROM users `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, limit int64
		var email, nick, algo string
		var verified, perm, totp, passkeys int
		var created time.Time
		if err := rows.Scan(&id, &email, &nick, &algo, &limit, &verified, &perm, &created, &totp, &passkeys); err != nil {
			return nil, 0, err
		}
		out = append(out, map[string]interface{}{
			"id": id, "email": email, "nickname": nick,
			"passwordAlgo": algo, "playerLimit": limit,
			"emailVerified": verified, "permission": perm,
			"totpEnabled": totp, "passkeyCount": passkeys,
			"createdAt": created.Format(time.RFC3339),
		})
	}
	return out, total, rows.Err()
}

// AdminTextures returns a page of texture records for the panel.
//
// The three filters are the questions an operator actually asks — 「这个人传的
// 那张在哪」(name / hash / uploader), 皮肤还是披风, 还在库里还是在货架上 — and
// none of them could be answered when the view only paged by id. The nickname
// rides along on the row because a bare `#7` says nothing about who to contact.
// `state` is deliberately one dropdown over two columns: 「已判违规」 is the
// verdict, 公开/私密 is the listing, and a struck texture always sits at
// public=0, so the three choices stay mutually meaningful.
func (m *Mysql) AdminTextures(ctx context.Context, q, typ, state string, page, size int) ([]map[string]interface{}, int, error) {
	size = listSize(size)
	d := m.db.Dialect()
	var cond []string
	var args []interface{}
	if s := strings.TrimSpace(q); s != "" {
		cond = append(cond, "("+d.CIContains("COALESCE(t.description, '')")+` OR `+
			d.CIContains("t.hash")+` OR `+d.CIContains("COALESCE(u.nickname, '')")+")")
		like := dialect.LikeContains(s)
		args = append(args, like, like, like)
	}
	switch typ {
	case "skin", "cape":
		cond = append(cond, `t.type = ?`)
		args = append(args, typ)
	}
	switch state {
	case "public":
		cond = append(cond, `t.public = 1`)
	case "private":
		cond = append(cond, `t.public = 0`)
	case "struck":
		cond = append(cond, `t.moderation = 'violation'`)
	}
	where := ""
	if len(cond) > 0 {
		where = "WHERE " + strings.Join(cond, " AND ")
	}
	from := ` FROM textures t LEFT JOIN users u ON u.id = t.uid ` + where
	var total int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*)`+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT t.id, t.uid, t.type, t.hash, COALESCE(t.model,''), COALESCE(t.description,''),
		        t.public, t.moderation, t.upload_at, COALESCE(u.nickname, '')`+from+`
		 ORDER BY t.id DESC LIMIT ? OFFSET ?`, append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, uid, pub int64
		var typ2, hash, model, name, moderation, nick string
		var up time.Time
		if err := rows.Scan(&id, &uid, &typ2, &hash, &model, &name, &pub, &moderation, &up, &nick); err != nil {
			return nil, 0, err
		}
		// Visibility and verdict travel together: with only the hash on screen,
		// a struck texture that is still listed looks exactly like a live one.
		row := map[string]interface{}{
			"id": id, "uid": uid, "type": typ2, "hash": hash, "model": model, "name": name,
			"nickname": nick, "public": pub == 1, "moderation": moderation,
			"uploadAt": up.Format(time.RFC3339),
		}
		if typ2 == "skin" {
			row["previewURL"] = avatargen.PreviewThumb(id)
		} else {
			row["previewURL"] = "" // no body render for a cape
		}
		out = append(out, row)
	}
	return out, total, rows.Err()
}

// AdminAudit pages the audit log and reports the whole count. It replaced
// RecentAudit(limit), which silently stopped showing history at the cap and gave
// the operator no way to know more rows exist.
func (m *Mysql) AdminAudit(ctx context.Context, q, action string, page, size int) ([]map[string]interface{}, int, error) {
	if page < 1 {
		page = 1
	}
	d := m.db.Dialect()
	var cond []string
	var args []interface{}
	if s := strings.TrimSpace(q); s != "" {
		// 「谁在什么时候干了什么」 is asked in names: the actor's nickname, the
		// action, and the ids/names inside the detail JSON all belong to one
		// search box rather than three.
		cond = append(cond, "("+d.CIContains("a.action")+` OR `+d.CIContains("COALESCE(a.detail, '{}')")+
			` OR `+d.CIContains("COALESCE(u.nickname, '')")+")")
		like := dialect.LikeContains(s)
		args = append(args, like, like, like)
	}
	if a := strings.TrimSpace(action); a != "" {
		cond = append(cond, `a.action = ?`)
		args = append(args, a)
	}
	where := ""
	if len(cond) > 0 {
		where = "WHERE " + strings.Join(cond, " AND ")
	}
	from := ` FROM audit_log a LEFT JOIN users u ON u.id = a.actor_uid ` + where
	var total int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*)`+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT a.id, COALESCE(a.actor_uid,0), a.action, COALESCE(a.detail,'{}'), a.created_at,
		        COALESCE(u.nickname, '')`+from+`
		 ORDER BY a.id DESC LIMIT ? OFFSET ?`, append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, actor int64
		var action2, detail, nick string
		var created time.Time
		if err := rows.Scan(&id, &actor, &action2, &detail, &created, &nick); err != nil {
			return nil, 0, err
		}
		out = append(out, map[string]interface{}{
			"id": id, "actorUid": actor, "actorName": nick, "action": action2, "detail": detail,
			"createdAt": created.Format(time.RFC3339),
		})
	}
	return out, total, rows.Err()
}

// AuditActions lists the action names actually present in the log, newest first.
// The dropdown is built from the data because the set grows with every feature
// that audits itself; a hardcoded list would silently hide the newer events.
func (m *Mysql) AuditActions(ctx context.Context) ([]string, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT DISTINCT action FROM audit_log ORDER BY action LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- players ----

var ErrPlayerLimit = errors.New("store: player limit reached")

// EffectivePlayerLimit is shared by account projections and admission.
func EffectivePlayerLimit(user, site int) int {
	if user > 0 {
		return user
	}
	if site > 0 {
		return site
	}
	return 3
}

// CreatePlayer uses the default site limit for accounts without an override.
func (m *Mysql) CreatePlayer(ctx context.Context, uid int64, name string) (int64, string, error) {
	return m.CreatePlayerWithLimit(ctx, uid, name, 0)
}

// CreatePlayerWithLimit adds a character. Generates a UUID per the legacy v3 rule
// (hex2bin(md5("OfflinePlayer:"+name)), byte6 |= 0x30, byte8 |= 0x80) and
// records it in uuid_map so renames never recompute it.
func (m *Mysql) CreatePlayerWithLimit(ctx context.Context, uid int64, name string, fallback int) (int64, string, error) {
	uuid := OfflineUUID(name)
	var pid int64
	err := m.identityTx(ctx, func(tx *dbx.Tx) error {
		// Count in a separate statement after the user lock has been
		// acquired. A subquery in the locking SELECT can see an older
		// snapshot taken before waiting for the previous creator.
		var limit, count int
		err := tx.QueryRowContext(ctx, "SELECT player_limit FROM users WHERE id=?"+tx.Engine().LockSQL(), uid).Scan(&limit)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM players WHERE uid=?", uid).Scan(&count); err != nil {
			return err
		}
		if count >= EffectivePlayerLimit(limit, fallback) {
			return ErrPlayerLimit
		}
		pid, err = tx.InsertReturningID(ctx, `INSERT INTO players (uid, name) VALUES (?,?)`, uid, name)
		if err != nil {
			return wrapPlayerCollision(err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO uuid_map (name, uuid, player_id) VALUES (?,?,?)`, name, uuid, pid)
		if err == nil {
			m.reserveProfiles(ctx, uuid)
		}
		return wrapPlayerCollision(err)
	})
	if err != nil {
		return 0, "", err
	}
	return pid, uuid, nil
}

// wrapPlayerCollision maps a players.name OR uuid_map unique-key collision onto
// ErrDuplicate — the same treatment AdminRenamePlayer gives at
// player_admin.go:103/:111. Without it, a name abandoned by a rename re-derives
// the identical OfflineUUID the renamed row still owns (铁律 2 keeps the uuid),
// the uuid_map insert fails on UNIQUE(uuid), and the raw driver error escapes as
// an opaque 500-shaped answer (CodeInternal) for what is really "the name is not
// available". The driver text is kept in the chain for diagnostics.
func wrapPlayerCollision(err error) error {
	if err == nil || !isDupKey(err) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrDuplicate, err)
}

var (
	ErrSlotTextureMissing = errors.New("store: slot texture not found")
	ErrSlotTypeMismatch   = errors.New("store: texture does not match slot")
)

// SetPlayerSlot updates only the requested slot so concurrent skin and cape
// changes cannot overwrite each other. Owner zero is the admin path.
// Direct store callers can bind their own uploads. Account handlers use
// SetPlayerSlotFromCloset so removing an upload from the closet takes effect.
func (m *Mysql) SetPlayerSlot(ctx context.Context, pid, owner int64, kind string, tid int64) error {
	return m.setPlayerSlot(ctx, pid, owner, kind, tid, false)
}

// SetPlayerSlotFromCloset is the account path. Even the uploader must still
// have the item collected. An explicit removal ends wearability.
func (m *Mysql) SetPlayerSlotFromCloset(ctx context.Context, pid, owner int64, kind string, tid int64) error {
	if owner <= 0 {
		return ErrNotFound
	}
	return m.setPlayerSlot(ctx, pid, owner, kind, tid, true)
}

func (m *Mysql) setPlayerSlot(ctx context.Context, pid, owner int64, kind string, tid int64, requireCloset bool) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := m.setSlotTx(ctx, tx, pid, owner, kind, tid, requireCloset); err != nil {
		return err
	}
	return tx.Commit()
}

// Writers acquire textures (ascending id), then users, players and finally
// closet rows. A clear skips the texture lock because it adds no reference.
// SQLite serializes the same transactions with BEGIN IMMEDIATE.
func lockUser(ctx context.Context, tx *dbx.Tx, uid int64) error {
	var one int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM users WHERE id=?"+tx.Engine().LockSQL(), uid).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func lockTexture(ctx context.Context, tx *dbx.Tx, tid int64) (uid int64, public bool, kind string, err error) {
	err = tx.QueryRowContext(ctx, "SELECT uid, public, type FROM textures WHERE id=?"+tx.Engine().LockSQL(), tid).Scan(&uid, &public, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (m *Mysql) setSlotTx(ctx context.Context, tx *dbx.Tx, pid, owner int64, kind string, tid int64, requireCloset bool) error {
	var col string
	switch kind {
	case "skin":
		col = "tid_skin"
	case "cape":
		col = "tid_cape"
	default:
		return errors.New("store: invalid texture slot")
	}
	lock := tx.Engine().LockSQL()
	var uploader int64
	var public bool
	var typ string
	var err error
	if tid != 0 {
		uploader, public, typ, err = lockTexture(ctx, tx, tid)
		if errors.Is(err, ErrNotFound) {
			return ErrSlotTextureMissing
		}
		if err != nil {
			return err
		}
	}
	var uid int64
	err = tx.QueryRowContext(ctx, "SELECT uid FROM players WHERE id=?"+lock, pid).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && owner != 0 && uid != owner {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if tid != 0 {
		if owner != 0 && (requireCloset || owner != uploader) {
			if !public && owner != uploader {
				return ErrForbidden
			}
			var one int
			err := tx.QueryRowContext(ctx, "SELECT 1 FROM user_closet WHERE user_uid=? AND texture_tid=? LIMIT 1"+lock, owner, tid).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrForbidden
			}
			if err != nil {
				return err
			}
		}
		if typ != kind {
			return ErrSlotTypeMismatch
		}
	}
	// The locked row establishes existence and ownership even for a MySQL
	// no-op (RowsAffected == 0). Explicit time also covers PostgreSQL/SQLite.
	if _, err := tx.ExecContext(ctx, "UPDATE players SET "+col+"=?, updated_at=? WHERE id=?", nullableTID(tid), m.now(), pid); err != nil {
		return err
	}
	return nil
}

// SetPlayerTextures points a player at texture ids (0 = clear).
//
// The zero means NULL, and it is decided here rather than with
// `CASE WHEN ? = 0 THEN NULL ELSE ? END`: PostgreSQL cannot type a placeholder
// that only ever appears inside such a comparison, so the same statement that
// MySQL and SQLite accept fails with "could not determine data type of
// parameter". Binding the value the caller already knows is also one fewer
// thing for the reader to unwrap.
func (m *Mysql) SetPlayerTextures(ctx context.Context, pid, skinTid, capeTid int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, tid := range []int64{min(skinTid, capeTid), max(skinTid, capeTid)} {
		if tid == 0 {
			continue
		}
		_, _, kind, err := lockTexture(ctx, tx, tid)
		if errors.Is(err, ErrNotFound) {
			return ErrSlotTextureMissing
		}
		if err != nil {
			return err
		}
		if (tid == skinTid && kind != "skin") || (tid == capeTid && kind != "cape") {
			return ErrSlotTypeMismatch
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET tid_skin=?,tid_cape=?,updated_at=? WHERE id=?`, nullableTID(skinTid), nullableTID(capeTid), m.now(), pid); err != nil {
		return err
	}
	return tx.Commit()
}

// nullableTID maps a legacy "0 means unset" texture id onto a NULL column.
func nullableTID(tid int64) any {
	if tid == 0 {
		return nil
	}
	return tid
}

// SetUserAvatar validates ownership and type under the same lock as
// DeleteTexture. A zero tid resets the avatar.
func (m *Mysql) SetUserAvatar(ctx context.Context, uid, tid int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setAvatarTx(ctx, tx, uid, tid); err != nil {
		return err
	}
	return tx.Commit()
}

func setAvatarTx(ctx context.Context, tx *dbx.Tx, uid, tid int64) error {
	if tid != 0 {
		owner, _, kind, err := lockTexture(ctx, tx, tid)
		if err != nil {
			return err
		}
		if owner != uid {
			return ErrForbidden
		}
		if kind != "skin" {
			return ErrSlotTypeMismatch
		}
	}
	if err := lockUser(ctx, tx, uid); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE users SET avatar_tid=? WHERE id=?`, nullableTID(tid), uid)
	return err
}

// UserAvatarHash returns the texture hash behind users.avatar_tid ("" when
// unset or the texture row is gone — avatar degrades to default skin).
func (m *Mysql) UserAvatarHash(ctx context.Context, uid int64) (string, error) {
	var h sql.NullString
	err := m.db.QueryRowContext(ctx,
		`SELECT t.hash FROM users u
		 LEFT JOIN textures t ON t.id = u.avatar_tid
		 WHERE u.id = ?`, uid).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return h.String, nil
}

// OfflineUUID reproduces the legacy v3 UUID rule byte-exactly
// (analysis/blessing-skin-plugins.md §2 — hex2bin(md5(...)) + variant bits).
func OfflineUUID(name string) string {
	sum := md5.Sum([]byte("OfflinePlayer:" + name)) //nolint:gosec
	b := sum[:]
	b[6] = (b[6] & 0x0f) | 0x30 // version 3
	b[8] = (b[8] & 0x3f) | 0x80 // RFC4122 variant
	return hex.EncodeToString(b)
}

func nullableStr(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
