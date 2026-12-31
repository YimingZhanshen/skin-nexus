package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

var errIdentityChanged = errors.New("store: player mapping changed before lock")

// Only SQL and tentative return values belong in fn. Notifications and audits
// run once, outside this transaction. Avoid InnoDB's gap locks on absent
// destinations and its stale repeatable-read snapshot after a player wait.
func (m *Mysql) identityTx(ctx context.Context, fn func(*dbx.Tx) error) error {
	var opts *sql.TxOptions
	if m.Engine() != dialect.SQLite {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	for attempt := 1; ; attempt++ {
		err := func() error {
			tx, err := m.db.BeginTx(ctx, opts)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err := fn(tx); err != nil {
				return err
			}
			return tx.Commit()
		}()
		if turn, _ := ctx.Value(profileTurnKey{}).(*profileTurn); turn != nil {
			// The connection has been returned to the pool. A rolled back
			// attempt must retire its place before retrying the transaction.
			if err != nil {
				turn.release()
			} else {
				turn.wait()
			}
		}
		if err == nil || attempt >= 3 || ctx.Err() != nil || !(errors.Is(err, errIdentityChanged) || dbx.IsTransactionConflict(err)) {
			return err
		}
	}
}

// The global lock order is user (if needed), players by id, then mappings
// by UUID. Discover participating player IDs without locking mappings. Never
// go back to acquire a missing player once the UUID phase has started.
func lockRemapRows(ctx context.Context, tx *dbx.Tx, ids []string) (map[string]sql.NullInt64, error) {
	var players map[int64]bool
	if tx.Engine() != dialect.SQLite {
		snapshot, err := readUUIDRows(ctx, tx, ids, false)
		if err != nil {
			return nil, err
		}
		players = make(map[int64]bool, len(snapshot))
		for _, pid := range snapshot {
			if pid.Valid {
				players[pid.Int64] = true
			}
		}
		table := "players"
		if tx.Engine() == dialect.MySQL {
			table += " FORCE INDEX (PRIMARY)"
		}
		query := "SELECT id FROM " + table + " WHERE id IN "
		err = visitKeyBatches(ctx, tx, slices.Sorted(maps.Keys(players)), query, " ORDER BY id"+tx.Engine().LockSQL(), func(rows *sql.Rows) error {
			var pid int64
			return rows.Scan(&pid)
		})
		if err != nil {
			return nil, err
		}
	}
	locked, err := readUUIDRows(ctx, tx, ids, true)
	if err != nil {
		return nil, err
	}
	if players != nil {
		for _, pid := range locked {
			if pid.Valid && !players[pid.Int64] {
				return nil, errIdentityChanged
			}
		}
	}
	return locked, nil
}

// ids is sorted and unique across the entire operation, before chunking.
// Constrain InnoDB's access path: an ORDER BY after a table scan would
// sort the output only, after the engine had already acquired locks.
func readUUIDRows(ctx context.Context, tx *dbx.Tx, ids []string, lock bool) (map[string]sql.NullInt64, error) {
	table, suffix := "uuid_map", ""
	if lock {
		if tx.Engine() == dialect.MySQL {
			table += " FORCE INDEX (uq_uuid_map_uuid)"
		}
		suffix = " ORDER BY uuid" + tx.Engine().LockSQL()
	}
	return mappingRows(ctx, tx, ids, "SELECT uuid, player_id FROM "+table+" WHERE uuid IN ", suffix)
}

func mappingRows[K int64 | string](ctx context.Context, tx *dbx.Tx, keys []K, query, suffix string) (map[string]sql.NullInt64, error) {
	out := make(map[string]sql.NullInt64, len(keys))
	err := visitKeyBatches(ctx, tx, keys, query, suffix, func(rows *sql.Rows) error {
		var id string
		var pid sql.NullInt64
		if err := rows.Scan(&id, &pid); err != nil {
			return err
		}
		out[id] = pid
		return nil
	})
	return out, err
}

func visitKeyBatches[K int64 | string](ctx context.Context, tx *dbx.Tx, keys []K, query, suffix string, visit func(*sql.Rows) error) error {
	for chunk := range slices.Chunk(keys, 800) {
		args := make([]any, len(chunk))
		for i, key := range chunk {
			args[i] = key
		}
		rows, err := tx.QueryContext(ctx, query+dialect.Placeholders(len(chunk))+suffix, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			if err := visit(rows); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

type playerMapping struct {
	uuid string
	pid  int64
}

// Every player in pids is already locked. Read candidate keys without
// locking the player_id index, then lock the authoritative mappings in
// exactly the same order as remapping. Keep these locks through COMMIT.
func lockPlayerMappings(ctx context.Context, tx *dbx.Tx, pids []int64) ([]playerMapping, error) {
	candidates, err := mappingRows(ctx, tx, pids, "SELECT uuid, player_id FROM uuid_map WHERE player_id IN ", "")
	if err != nil {
		return nil, err
	}
	ids := slices.Sorted(maps.Keys(candidates))
	locked, err := readUUIDRows(ctx, tx, ids, true)
	if err != nil {
		return nil, err
	}
	mappings := make([]playerMapping, 0, len(ids))
	for _, id := range ids {
		pid := locked[id]
		if !pid.Valid || pid != candidates[id] {
			return nil, errIdentityChanged
		}
		mappings = append(mappings, playerMapping{uuid: id, pid: pid.Int64})
	}
	return mappings, nil
}

func deletePlayerMappings(ctx context.Context, tx *dbx.Tx, names map[int64]string) ([][2]string, error) {
	mappings, err := lockPlayerMappings(ctx, tx, slices.Sorted(maps.Keys(names)))
	if err != nil {
		return nil, err
	}
	var retired [][2]string
	for _, row := range mappings {
		if _, err := tx.ExecContext(ctx, "DELETE FROM uuid_map WHERE uuid=? AND player_id=?", row.uuid, row.pid); err != nil {
			return nil, err
		}
		if row.uuid != "" {
			retired = append(retired, [2]string{row.uuid, names[row.pid]})
		}
	}
	return retired, nil
}
