// audit.go: audit trail writes + shared lookups used by the phase-2
// integration surfaces (union events, OIDC admin events, queryemail).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"skin-nexus/server/internal/dbx"
)

// InsertAudit appends one audit row. actorUID 0 = system/union event (the
// column stays NULL, matching AdminAudit's COALESCE(actor_uid,0)).
// detail is marshalled to JSON; marshal failures degrade to a plain string
// so an audit write never breaks the calling flow.
func (m *Mysql) InsertAudit(ctx context.Context, actorUID int64, action string, detail any) {
	if action == "" {
		return
	}
	_, _ = m.db.Statements(ctx).ExecContext(ctx,
		`INSERT INTO audit_log (actor_uid, action, detail, created_at) VALUES (?,?,?,?)`,
		auditActor(actorUID), action, auditPayload(detail), m.now().UTC())
}

func auditActor(actorUID int64) sql.NullInt64 {
	if actorUID > 0 {
		return sql.NullInt64{Int64: actorUID, Valid: true}
	}
	return sql.NullInt64{}
}

func auditPayload(detail any) any {
	switch d := detail.(type) {
	case nil:
		return nil
	case string:
		return d
	default:
		if b, err := json.Marshal(d); err == nil {
			return string(b)
		}
		return "unmarshalable detail"
	}
}

func insertAuditTx(ctx context.Context, tx *dbx.Tx, actorUID int64, action string, detail any, now time.Time) error {
	if action == "" {
		return errors.New("store: audit action is required")
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log (actor_uid, action, detail, created_at) VALUES (?,?,?,?)`,
		auditActor(actorUID), action, auditPayload(detail), now.UTC())
	return err
}

func (m *Mysql) withSAAudit(ctx context.Context, actorUID int64, action string, detail any, mutate func(*dbx.Tx) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mutate(tx); err != nil {
		return err
	}
	if err := insertAuditTx(ctx, tx, actorUID, action, detail, m.now()); err != nil {
		return err
	}
	return tx.Commit()
}

// MailFailureActions are the audit rows that mean "a letter did not leave".
// The names are duplicated as INLINE LITERALS at each InsertAudit call site on
// purpose: scripts/check-locales.mjs rule 8 only sees depth-1 string literals,
// so passing a constant would make the action invisible to the bilingual gate
// and its locale key would be flagged as dead copy.
var MailFailureActions = []string{
	"password_reset_mail_failed",
	"email_verify_mail_failed",
	"mail_test_failed",
}

// CountMailFailuresSince counts undelivered letters in the window. since is
// computed by the caller on the Go clock (no NOW()/DATE_ADD in SQL).
func (m *Mysql) CountMailFailuresSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_log WHERE action IN (?,?,?) AND created_at >= ?`,
		MailFailureActions[0], MailFailureActions[1], MailFailureActions[2], since).Scan(&n)
	return n, err
}

// EmailByPlayerName resolves a player name to its owning account email
// (players JOIN users). Backs union queryemail (Hooks.QueryEmailFunc).
func (m *Mysql) EmailByPlayerName(ctx context.Context, name string) (string, bool, error) {
	var email sql.NullString
	err := m.db.QueryRowContext(ctx,
		`SELECT u.email FROM players p JOIN users u ON u.id = p.uid
		 WHERE `+m.db.Dialect().CIEquals("p.name")+` LIMIT 1`, name).
		Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return email.String, email.Valid && email.String != "", nil
}

// GetOptions reads only the caller's requested keys, including explicit empty values.
func (m *Mysql) GetOptions(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	marks := strings.Repeat("?,", len(keys)-1) + "?"
	rows, err := m.db.QueryContext(ctx, "SELECT k,v FROM options WHERE k IN ("+marks+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v.String
	}
	return out, rows.Err()
}

// GetOption reads one runtime setting, preserving explicit empty values.
func (m *Mysql) GetOption(ctx context.Context, k string) (string, bool, error) {
	var v sql.NullString
	var stmt dbx.Statements = m.db
	query := "SELECT v FROM options WHERE k = ?"
	if strings.HasPrefix(k, "plugin_enabled:") {
		stmt = m.db.Statements(ctx)
		if stmt != m.db {
			query += m.Engine().LockSQL()
		}
	}
	err := stmt.QueryRowContext(ctx, query, k).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v.String, true, nil
}

func (m *Mysql) SetOption(ctx context.Context, k, v string) error {
	q, err := m.db.Dialect().Upsert("options", []string{"k", "v"}, []string{"k"}, []string{"v"})
	if err != nil {
		return err
	}
	_, err = m.db.Statements(ctx).ExecContext(ctx, q, k, v)
	return err
}

// GetUnionKV / SetUnionKV are the union_kv escape-hatch accessors (0004).
// Kept separate from options so union state never collides with site options.
func (m *Mysql) GetUnionKV(ctx context.Context, k string) (string, bool, error) {
	var v sql.NullString
	err := m.db.QueryRowContext(ctx, `SELECT v FROM union_kv WHERE k = ?`, k).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v.String, true, nil
}

func (m *Mysql) SetUnionKV(ctx context.Context, k, v string) error {
	q, err := m.db.Dialect().Upsert("union_kv", []string{"k", "v"}, []string{"k"}, []string{"v"})
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx, q, k, v)
	return err
}

// SaveUnionSigningKey keeps the deployed KV names. Either both rows move
// to the new generation or readers continue to see the previous pair.
func (m *Mysql) SaveUnionSigningKey(ctx context.Context, material, version string) error {
	q, err := m.db.Dialect().Upsert("union_kv", []string{"k", "v"}, []string{"k"}, []string{"v"})
	if err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, q, "union_private_key", material); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, q, "union_private_key_version", version); err != nil {
		return err
	}
	return tx.Commit()
}

// A single statement also prevents mixing two committed generations at boot.
// Legacy installations may have only a key and no version row.
func (m *Mysql) UnionSigningKey(ctx context.Context) (string, string, error) {
	var material, version sql.NullString
	err := m.db.QueryRowContext(ctx, `SELECT k.v, v.v FROM union_kv k
		LEFT JOIN union_kv v ON v.k = ? WHERE k.k = ?`, "union_private_key_version", "union_private_key").Scan(&material, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return material.String, version.String, err
}
