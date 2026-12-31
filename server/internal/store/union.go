// union.go: store queries backing the MUA Union Hooks (inbound surface).
// Kept out of the union package per repo rule (new queries live in store).
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

// ErrUUIDConflict: the requested uuid is already mapped to another local row
// — a blind rewrite would corrupt identity (MUA review P1).
var ErrUUIDConflict = errors.New("uuid already mapped locally")

// RemapTimeout covers the entire signed batch, including collision checks.
const RemapTimeout = time.Minute

// isDupKey is this package's name for dbx's three-engine unique-violation
// test — the predicate behind every ErrDuplicate answer the API gives.
func isDupKey(err error) bool { return dbx.IsDuplicateKey(err) }

// ProfileNameByUUID returns {uuid: name} for every mapped player — backs
// union.Hooks.ProfileListFunc (POST /sync payload).
func (m *Mysql) ProfileNameByUUID(ctx context.Context) (map[string]string, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT u.uuid, p.name FROM uuid_map u JOIN players p ON p.id = u.player_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var uuid, name string
		if err := rows.Scan(&uuid, &name); err != nil {
			return nil, err
		}
		out[uuid] = name
	}
	return out, rows.Err()
}

// RemapUUIDs applies a hub-issued {old: new} batch to uuid_map. Only mapped
// rows (player_id NOT NULL) are touched. Hardened per MUA review P1
// (2026-10-23): deterministic sorted iteration (map order made chains
// nondeterministic), values normalized + validated to canonical 32-lowercase-
// hex before write (hub strings like dashed/uppercase uuids used to either
// abort the batch in strict mode or SILENTLY TRUNCATE into a wrong identity),
// and per-entry duplicate collisions skip instead of rolling back the whole
// batch (merge batches {"m1":"T","m2":"T"} and chains {"A":"B","B":"C"} are
// normal hub broadcasts). Returns the true applied/skipped counts so the
// audit trail reflects reality instead of len(batch).
func (m *Mysql) RemapUUIDs(ctx context.Context, remap map[string]string) (applied, skipped int, err error) {
	keys := slices.Sorted(maps.Keys(remap))
	pairs := make([]uuidMove, 0, len(keys))
	ids := make(map[string]struct{}, 2*len(keys))
	for _, raw := range keys {
		from, to := normalizeUUID(raw), normalizeUUID(remap[raw])
		if isHexUUID(from) && isHexUUID(to) && from != to {
			pairs = append(pairs, uuidMove{from, to})
			ids[from], ids[to] = struct{}{}, struct{}{}
		}
	}
	// A concurrent insert can occupy a previously empty destination. A
	// unique violation aborts a PostgreSQL transaction, so retry the whole
	// snapshot and classify the newly occupied destination in sorted order.
	ordered := slices.Sorted(maps.Keys(ids))
	for attempt := 0; ; attempt++ {
		err = m.identityTx(ctx, func(tx *dbx.Tx) error {
			var err error
			applied, err = applyRemap(ctx, tx, pairs, ordered)
			return err
		})
		if err == nil {
			return applied, len(keys) - applied, nil
		}
		if attempt != 0 || !isDupKey(err) {
			return 0, 0, err
		}
	}
}

type uuidMove struct{ from, to string }

func applyRemap(ctx context.Context, tx *dbx.Tx, pairs []uuidMove, ids []string) (int, error) {
	locked, err := lockRemapRows(ctx, tx, ids)
	if err != nil {
		return 0, err
	}
	// An orphan occupies a destination but is never a source.
	occupied := make(map[string]string, len(locked))
	for id, pid := range locked {
		id = strings.ToLower(id)
		occupied[id] = ""
		if pid.Valid {
			occupied[id] = id
		}
	}
	// Simulate each input pair in raw-key order, even when one row moves
	// several times or two spellings normalize to the same UUID.
	applied := 0
	for _, p := range pairs {
		row := occupied[p.from]
		if _, taken := occupied[p.to]; taken || row == "" {
			continue
		}
		delete(occupied, p.from)
		occupied[p.to] = row
		applied++
	}
	final := make(map[string]string, applied)
	for id, row := range occupied {
		if row != "" && row != id {
			final[row] = id
		}
	}
	// Unique indexes can be checked row-by-row within an UPDATE. Vacate
	// only reused sources first so no batch depends on SQL's row order.
	var stage, moves []uuidMove
	for _, from := range ids {
		to, changed := final[from]
		if !changed {
			continue
		}
		if _, reused := occupied[from]; reused {
			var b [16]byte
			rand.Read(b[:])
			tmp := hex.EncodeToString(b[:])
			stage = append(stage, uuidMove{from, tmp})
			from = tmp
		}
		moves = append(moves, uuidMove{from, to})
	}
	for _, batch := range [][]uuidMove{stage, moves} {
		if err := writeUUIDMoves(ctx, tx, batch); err != nil {
			return 0, err
		}
	}
	return applied, nil
}

// Three binds per move, below even SQLite's older 999-parameter limit.
func writeUUIDMoves(ctx context.Context, tx *dbx.Tx, moves []uuidMove) error {
	for chunk := range slices.Chunk(moves, 300) {
		args := make([]any, 0, 3*len(chunk))
		for _, p := range chunk {
			args = append(args, p.from, p.to)
		}
		for _, p := range chunk {
			args = append(args, p.from)
		}
		res, err := tx.ExecContext(ctx, `UPDATE uuid_map SET uuid = CASE uuid `+
			strings.Repeat("WHEN ? THEN ? ", len(chunk))+
			`ELSE uuid END WHERE player_id IS NOT NULL AND uuid IN `+dialect.Placeholders(len(chunk)), args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != int64(len(chunk)) {
			return errors.New("union: UUID mapping changed during remap")
		}
	}
	return nil
}

// ConvergeUUID converges one local row after the hub accepted a user-initiated
// remap (MUA review P1: the requesting site used to answer ok while its OWN
// row kept the stale uuid — the exact 1.19+ signed-profile breakage the
// remap exists to fix). Returns ErrUUIDConflict when the target uuid is
// already mapped locally (merge needs a human), ErrNotFound when the me row
// is gone.
func (m *Mysql) ConvergeUUID(ctx context.Context, me, target string) error {
	ids := []string{me, target}
	slices.Sort(ids)
	err := m.identityTx(ctx, func(tx *dbx.Tx) error {
		if _, err := lockRemapRows(ctx, tx, slices.Compact(ids)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE uuid_map SET uuid = ? WHERE uuid = ? AND player_id IS NOT NULL`, target, me)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if isDupKey(err) {
		return ErrUUIDConflict
	}
	return err
}

// normalizeUUID canonicalizes to the uuid_map contract: 32 lowercase hex,
// no dashes (hub values arrive as untyped strings).
func normalizeUUID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.ReplaceAll(s, "-", "")
}

func isHexUUID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// PlayerUUIDsOwnedBy returns the canonical uuids of one user's players —
// ownership check helper for union user endpoints (defense in depth beside
// the per-player lookup).
func (m *Mysql) PlayerUUIDsOwnedBy(ctx context.Context, uid int64) (map[string]bool, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT u.uuid FROM uuid_map u JOIN players p ON p.id = u.player_id WHERE p.uid = ?`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var uuid string
		if err := rows.Scan(&uuid); err != nil {
			return nil, err
		}
		out[uuid] = true
	}
	return out, rows.Err()
}
