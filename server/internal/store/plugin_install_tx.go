package store

import "context"

type InstallTxRecord struct {
	ID          string
	Plugin      string
	Kind        string
	FromVersion string
	ToVersion   string
	Source      string
	State       string
	Error       string
	ActorUID    int64
}

func (m *Mysql) CreateInstallTx(ctx context.Context, tx InstallTxRecord) error {
	_, err := m.db.ExecContext(ctx,
		`INSERT INTO plugin_install_tx (id, plugin, kind, from_version, to_version, source, state, error, actor_uid)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		tx.ID, tx.Plugin, tx.Kind, nullableStr(tx.FromVersion), nullableStr(tx.ToVersion),
		tx.Source, tx.State, nullableStr(tx.Error), tx.ActorUID)
	return err
}

func (m *Mysql) UpdateInstallTx(ctx context.Context, id, state, errText string) error {
	res, err := m.db.Statements(ctx).ExecContext(ctx,
		`UPDATE plugin_install_tx SET state=?, error=?, updated_at=? WHERE id=?`,
		state, nullableStr(errText), m.now().UTC(), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// A locking read on a fresh transaction waits for an in-flight COMMIT to
// settle even when the client lost the original connection.
func (m *Mysql) InstallTxState(ctx context.Context, id string) (string, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, "SELECT state FROM plugin_install_tx WHERE id=?"+tx.Engine().LockSQL(), id).Scan(&state)
	return state, err
}

// An ordinary activation publishes its ledger ID before BEGIN and updates
// that row last. A new host can see "verifying" even when the option and
// metadata are both first inserts, invisible to PostgreSQL locking reads.
// Managed changes have their own on-disk journals and recovery path.
func (m *Mysql) settlePluginActivations(ctx context.Context) error {
	rows, err := m.db.QueryContext(ctx,
		"SELECT id FROM plugin_install_tx WHERE kind='activate' AND state='verifying' ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		pending = append(pending, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Wait by primary key only. Never hold ledger locks while acquiring
	// plugin locks or reuse an earlier repeatable-read snapshot for options.
	for _, id := range pending {
		if _, err := m.InstallTxState(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
