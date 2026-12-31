package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"skin-nexus/server/internal/dbx"
)

// ErrTextureInUse: characters, a closet entry or an avatar still points at the
// texture. The caller either unbinds it (force) or tells the user what blocks it.
var ErrTextureInUse = errors.New("store: texture still in use")

// ErrBusy: another writer holds this content address. Advisory locks are taken
// with a short timeout so a stuck peer surfaces as a retryable answer instead of
// a hanging request.
var ErrBusy = errors.New("store: texture busy, retry")

// TextureRefs counts what refers to one texture row.
type TextureRefs struct {
	Players []string
	Closets int
	Avatars int
}

func (r TextureRefs) Empty() bool {
	return len(r.Players) == 0 && r.Closets == 0 && r.Avatars == 0
}

// DeleteResult reports what was removed and how much of the content is left.
type DeleteResult struct {
	Hash      string
	Type      string
	ShareLeft int
	Refs      TextureRefs
}

// WithHashLock serialises work on one content address across the whole server.
// Uploads write the file before the row exists and deletion removes the file
// once no row refers to it, so the two must not interleave; no other mechanism
// covers both without a new table. Row locks alone cannot: the upload's file
// write happens outside any transaction.
//
// Everything that touches a hash's file life must run inside this lock, and
// must take database row locks only while already holding it — otherwise two
// orders of acquisition become possible.
func (m *Mysql) WithHashLock(ctx context.Context, hash string, fn func(context.Context) error) error {
	// One acquisition budget covers the local queue, connection reservation,
	// pool and advisory lock. The protected work retains the caller's ctx.
	waitCtx, cancel := context.WithTimeoutCause(ctx, 5*time.Second, ErrBusy)
	defer cancel()
	waitError := func(err error) error {
		if context.Cause(waitCtx) == ErrBusy {
			return ErrBusy
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	// SQLite's write lock does not cover the file operations between SQL
	// statements. Queue contenders here before reserving any DB connection.
	done := make(chan struct{})
	for {
		if err := waitCtx.Err(); err != nil {
			return waitError(err)
		}
		wait, loaded := m.hashLocks.LoadOrStore(hash, done)
		if !loaded {
			break
		}
		select {
		case <-waitCtx.Done():
			return waitError(waitCtx.Err())
		case <-wait.(chan struct{}):
		}
	}
	defer func() { m.hashLocks.Delete(hash); close(done) }()

	if m.hashSlots != nil {
		select {
		case m.hashSlots <- struct{}{}:
			defer func() { <-m.hashSlots }()
		case <-waitCtx.Done():
			return waitError(waitCtx.Err())
		}
	}
	acquire, release, supported := m.db.Dialect().SessionLock(0)
	if !supported {
		if err := waitCtx.Err(); err != nil {
			return waitError(err)
		}
		cancel()
		return fn(ctx)
	}
	conn, err := m.db.Conn(waitCtx)
	if err != nil {
		return waitError(fmt.Errorf("hash lock: %w", err))
	}
	defer conn.Close()

	// MySQL caps lock names at 64 characters; the first 32 hex digits identify
	// a content address well beyond any realistic collision set, and a
	// collision would only cost an extra serialization.
	name := "tex:" + hash[:min(len(hash), 32)]
	// Both engines try without blocking. Poll only within the remaining time.
	for {
		var got sql.NullInt64
		// The lock statement runs on a pinned *sql.Conn, which is not the
		// rewriting wrapper — bind the placeholder here or PostgreSQL never
		// sees $1.
		if err := conn.QueryRowContext(waitCtx, m.db.Bind(acquire), name).Scan(&got); err != nil {
			// Cancellation can race a successful acquire on the server.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			return waitError(fmt.Errorf("hash lock %s: %w", name, err))
		}
		if !got.Valid {
			return fmt.Errorf("hash lock %s: not granted", name)
		}
		if got.Int64 == 1 {
			break
		}
		select {
		case <-waitCtx.Done():
			return waitError(waitCtx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	// The lock belongs to this connection and the pool hands the same
	// connection to the next caller, so releasing it is not optional. Deferred
	// in this order: release first, then return the connection.
	defer func() {
		// Preserve time for returning a committed result to JS. Do not give
		// cleanup a fresh execution window after cancellation.
		budget := 5 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)/2)
		}
		releaseCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		var released sql.NullInt64
		err := conn.QueryRowContext(releaseCtx, m.db.Bind(release), name).Scan(&released)
		if err != nil || !released.Valid || released.Int64 != 1 {
			// A session with an unreleased advisory lock must never reenter the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if err := waitCtx.Err(); err != nil {
		return waitError(err)
	}
	cancel()
	return fn(ctx)
}

// TextureContentRef reads the content address and type of one texture, so the
// caller can take its lock and describe the operation before the transaction.
func (m *Mysql) TextureContentRef(ctx context.Context, tid int64) (string, string, error) {
	var hash, typ string
	err := m.db.QueryRowContext(ctx, `SELECT hash, type FROM textures WHERE id = ?`, tid).Scan(&hash, &typ)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("texture hash: %w", err)
	}
	return hash, typ, nil
}

// DeleteTexture removes one texture row with its moderation evidence, unbinding
// whatever refers to it when force allows. It reports ErrTextureInUse together
// with the blockers so the caller can name them.
//
// It does not touch the file: the caller decides that from ShareLeft, and must
// hold the hash lock across both.
func (m *Mysql) DeleteTexture(ctx context.Context, tid, ownerUID, actorUID int64, force bool, reason string) (DeleteResult, error) {
	var out DeleteResult
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out, err = m.deleteTextureTx(ctx, tx, tid, ownerUID, actorUID, force, reason)
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (m *Mysql) deleteTextureTx(ctx context.Context, tx *dbx.Tx, tid, ownerUID, actorUID int64, force bool, reason string) (DeleteResult, error) {
	var out DeleteResult
	var err error
	var uid int64
	err = tx.QueryRowContext(ctx,
		"SELECT uid, hash, type FROM textures WHERE id = ?"+tx.Engine().LockSQL(), tid).
		Scan(&uid, &out.Hash, &out.Type)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, fmt.Errorf("texture delete read: %w", err)
	}
	if ownerUID != 0 && uid != ownerUID {
		return out, ErrForbidden
	}

	refs, err := textureRefs(ctx, tx, tid)
	if err != nil {
		return out, err
	}
	out.Refs = refs
	if !refs.Empty() && !force {
		return out, ErrTextureInUse
	}
	if err := unbindTexture(ctx, tx, tid, m.now()); err != nil {
		return out, err
	}

	// The tombstone is written from the row itself, so the evidence is exactly
	// what was stored, and no second read can slip between the two.
	res, err := tx.ExecContext(ctx,
		`INSERT INTO texture_tombstones
		   (texture_id, uid, type, hash, model, description, source, source_url,
		    public, moderation, upload_at, deleted_by, deleted_at, reason)
		 SELECT id, uid, type, hash, model, description, COALESCE(source,''), source_url,
		        public, moderation, upload_at, ?, ?, ?
		   FROM textures WHERE id = ?`, actorUID, m.now().UTC(), reason, tid)
	if err != nil {
		return out, fmt.Errorf("texture tombstone: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return out, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM textures WHERE id = ?`, tid); err != nil {
		return out, fmt.Errorf("texture row delete: %w", err)
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM textures WHERE hash = ?`, out.Hash).Scan(&out.ShareLeft); err != nil {
		return out, fmt.Errorf("texture share count: %w", err)
	}
	return out, nil
}

func textureRefs(ctx context.Context, tx *dbx.Tx, tid int64) (TextureRefs, error) {
	var refs TextureRefs
	rows, err := tx.QueryContext(ctx,
		`SELECT name FROM players WHERE tid_skin = ? OR tid_cape = ? ORDER BY id LIMIT 10`, tid, tid)
	if err != nil {
		return refs, fmt.Errorf("texture refs players: %w", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return refs, err
		}
		refs.Players = append(refs.Players, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return refs, err
	}
	rows.Close()

	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_closet WHERE texture_tid = ?`, tid).Scan(&refs.Closets); err != nil {
		return refs, fmt.Errorf("texture refs closet: %w", err)
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE avatar_tid = ?`, tid).Scan(&refs.Avatars); err != nil {
		return refs, fmt.Errorf("texture refs avatar: %w", err)
	}
	return refs, nil
}

// The locked parent prevents new references. Read candidate IDs without
// locking ranges, then write by primary key in ascending order. Recheck the
// predicate in case a concurrent clear, owner transfer or replacement won.
// In particular, two forced deletions can share players in opposite slots.
func visitReferences(ctx context.Context, tx *dbx.Tx, query string, visit func(int64) error, args ...any) error {
	rows, err := tx.QueryContext(ctx, query+" ORDER BY id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func clearClosetRefs(ctx context.Context, tx *dbx.Tx, column string, value int64) error {
	return visitReferences(ctx, tx, "SELECT id FROM user_closet WHERE "+column+"=?", func(id int64) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM user_closet WHERE id=? AND "+column+"=?", id, value)
		return err
	}, value)
}

// unbindTexture holds the texture first, then users, players and closet.
func unbindTexture(ctx context.Context, tx *dbx.Tx, tid int64, now time.Time) error {
	if err := visitReferences(ctx, tx, "SELECT id FROM users WHERE avatar_tid=?", func(id int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE users SET avatar_tid=NULL WHERE id=? AND avatar_tid=?", id, tid)
		return err
	}, tid); err != nil {
		return fmt.Errorf("unbind avatars: %w", err)
	}
	if err := visitReferences(ctx, tx, "SELECT id FROM players WHERE tid_skin=? OR tid_cape=?", func(id int64) error {
		_, err := tx.ExecContext(ctx, `UPDATE players SET tid_skin=NULLIF(tid_skin,?),tid_cape=NULLIF(tid_cape,?),updated_at=?
 WHERE id=? AND (tid_skin=? OR tid_cape=?)`, tid, tid, now, id, tid, tid)
		return err
	}, tid, tid); err != nil {
		return fmt.Errorf("unbind players: %w", err)
	}
	return clearClosetRefs(ctx, tx, "texture_tid", tid)
}
