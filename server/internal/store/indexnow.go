package store

// indexnow.go — the IndexNow submission ledger (M7). Every URL the site wants
// to announce is recorded here first (pending), then marked ok or failed with
// a retry deadline. The dispatcher (internal/indexnow) is the only writer of
// attempts/status; the admin panel reads counts and rows and can requeue
// failed ones.
//
// The store implements indexnow.Ledger, which is why DueIndexNowSubmissions
// returns indexnow.Submission: the protocol package stays free of SQL and
// this package only imports its plain data type.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/indexnow"
)

// IndexNowSubmission is one row as shown in the admin panel.
type IndexNowSubmission struct {
	ID             int64      `json:"id"`
	URL            string     `json:"url"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	LastHTTPStatus int        `json:"lastHttpStatus"`
	LastError      string     `json:"lastError"`
	NextAttemptAt  *time.Time `json:"nextAttemptAt"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

// IndexNowCounts is the ledger summary grouped by status.
type IndexNowCounts struct {
	OK      int `json:"ok"`
	Pending int `json:"pending"`
	Failed  int `json:"failed"`
}

func indexNowURLHash(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

// EnqueueIndexNow upserts urls as pending submissions due immediately. A URL
// already in the ledger is reset (attempts back to 0), because a fresh event
// is a fresh reason to announce it.
func (m *Mysql) EnqueueIndexNow(ctx context.Context, urls []string, now time.Time) (int, error) {
	if len(urls) == 0 {
		return 0, nil
	}
	now = now.UTC()
	q, err := m.db.Dialect().Upsert("indexnow_submissions",
		[]string{"url_hash", "url", "status", "attempts", "last_http_status", "last_error", "next_attempt_at", "created_at", "updated_at"},
		[]string{"url_hash"},
		[]string{"url", "status", "attempts", "last_http_status", "last_error", "next_attempt_at", "updated_at"})
	if err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(urls))
	n := 0
	for _, u := range urls {
		if u == "" {
			continue
		}
		h := indexNowURLHash(u)
		if seen[h] {
			continue
		}
		seen[h] = true
		if _, err := m.db.ExecContext(ctx, q, h, u, indexnow.StatusPending, 0, 0, "", now, now, now); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// DueIndexNowSubmissions returns the rows whose next attempt is due, capped by
// limit. Failed rows stay eligible until attempts reaches MaxAttempts.
func (m *Mysql) DueIndexNowSubmissions(ctx context.Context, now time.Time, limit int) ([]indexnow.Submission, error) {
	if limit <= 0 {
		limit = indexnow.DefaultSweepLimit
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, url, attempts FROM indexnow_submissions
		 WHERE status IN ('pending','failed') AND next_attempt_at IS NOT NULL AND next_attempt_at <= ? AND attempts < ?
		 ORDER BY next_attempt_at ASC, id ASC LIMIT ?`,
		now.UTC(), indexnow.MaxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]indexnow.Submission, 0, limit)
	for rows.Next() {
		var s indexnow.Submission
		if err := rows.Scan(&s.ID, &s.URL, &s.Attempts); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MarkIndexNowSuccess records an accepted submission.
func (m *Mysql) MarkIndexNowSuccess(ctx context.Context, url string, httpStatus int, now time.Time) error {
	_, err := m.db.ExecContext(ctx,
		`UPDATE indexnow_submissions
		 SET status = ?, attempts = attempts + 1, last_http_status = ?, last_error = '', next_attempt_at = NULL, updated_at = ?
		 WHERE url_hash = ?`,
		indexnow.StatusOK, httpStatus, now.UTC(), indexNowURLHash(url))
	return err
}

// MarkIndexNowFailure records a rejected or unreachable attempt. A non-terminal
// failure keeps a retry deadline; the terminal one leaves next_attempt_at NULL
// so the sweep never picks the row again until an operator requeues it.
func (m *Mysql) MarkIndexNowFailure(ctx context.Context, url string, httpStatus int, lastErr string, nextAttemptAt time.Time, terminal bool, now time.Time) error {
	var next any
	if !terminal && !nextAttemptAt.IsZero() {
		next = nextAttemptAt.UTC()
	}
	_, err := m.db.ExecContext(ctx,
		`UPDATE indexnow_submissions
		 SET status = ?, attempts = attempts + 1, last_http_status = ?, last_error = ?, next_attempt_at = ?, updated_at = ?
		 WHERE url_hash = ?`,
		indexnow.StatusFailed, httpStatus, truncateRunes(lastErr, 255), next, now.UTC(), indexNowURLHash(url))
	return err
}

// ListIndexNowSubmissions pages the ledger, newest activity first. An unknown
// status means "all".
func (m *Mysql) ListIndexNowSubmissions(ctx context.Context, status string, page, size int) ([]IndexNowSubmission, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	where := ""
	var args []any
	switch status {
	case indexnow.StatusPending, indexnow.StatusOK, indexnow.StatusFailed:
		where = " WHERE status = ?"
		args = append(args, status)
	}
	var total int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM indexnow_submissions`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, url, status, attempts, last_http_status, last_error, next_attempt_at, created_at, updated_at
		 FROM indexnow_submissions`+where+` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]IndexNowSubmission, 0, size)
	for rows.Next() {
		var s IndexNowSubmission
		var next sql.NullTime
		if err := rows.Scan(&s.ID, &s.URL, &s.Status, &s.Attempts, &s.LastHTTPStatus, &s.LastError, &next, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, 0, err
		}
		s.CreatedAt = s.CreatedAt.UTC()
		s.UpdatedAt = s.UpdatedAt.UTC()
		if next.Valid {
			t := next.Time.UTC()
			s.NextAttemptAt = &t
		}
		out = append(out, s)
	}
	return out, total, rows.Err()
}

// CountIndexNowSubmissions returns the ok/pending/failed totals.
func (m *Mysql) CountIndexNowSubmissions(ctx context.Context) (IndexNowCounts, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM indexnow_submissions GROUP BY status`)
	if err != nil {
		return IndexNowCounts{}, err
	}
	defer rows.Close()
	var c IndexNowCounts
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return IndexNowCounts{}, err
		}
		switch status {
		case indexnow.StatusOK:
			c.OK = n
		case indexnow.StatusPending:
			c.Pending = n
		case indexnow.StatusFailed:
			c.Failed = n
		}
	}
	return c, rows.Err()
}

// RetryFailedIndexNow requeues every failed row as pending with a fresh
// attempt budget, due immediately.
func (m *Mysql) RetryFailedIndexNow(ctx context.Context, now time.Time) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`UPDATE indexnow_submissions
		 SET status = ?, attempts = 0, next_attempt_at = ?, updated_at = ?
		 WHERE status = ?`,
		indexnow.StatusPending, now.UTC(), now.UTC(), indexnow.StatusFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeIndexNowSubmissions deletes accepted rows last updated before cutoff.
// Pending and failed rows are kept: they still describe work the operator may
// need to see.
func (m *Mysql) PurgeIndexNowSubmissions(ctx context.Context, before time.Time) (int64, error) {
	res, err := m.db.ExecContext(ctx,
		`DELETE FROM indexnow_submissions WHERE status = ? AND updated_at < ?`,
		indexnow.StatusOK, before.UTC())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
