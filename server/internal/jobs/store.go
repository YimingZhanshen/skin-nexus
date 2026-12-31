// Package jobs is the durable plugin job queue (host_jobs table). It owns
// only persistence and leasing; plugin execution lives in internal/plugin.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/metrics"
)

var (
	ErrNotFound  = errors.New("jobs: not found")
	ErrNotFailed = errors.New("jobs: not in failed state")
)

type Job struct {
	ID          string
	Plugin      string
	Handler     string
	OwnerUID    int64
	State       string
	Payload     []byte
	Cursor      []byte
	Result      []byte
	Progress    int
	Message     string
	LastError   string
	Attempts    int
	MaxAttempts int
	Reclaims    int
	RunAfter    time.Time
	LeaseOwner  string
	LeaseUntil  time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	StartedAt   time.Time
	FinishedAt  time.Time
}

type Store struct{ db *dbx.DB }

func New(db *dbx.DB) *Store { return &Store{db: db} }

const cols = `id, plugin, handler, owner_uid, state, payload, job_cursor, result,
 progress, message, COALESCE(last_error,''), attempts, max_attempts, reclaims,
 run_after, lease_owner, lease_until, created_at, updated_at, started_at, finished_at`

func scan(s interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var cursor, result []byte
	var leaseUntil, started, finished sql.NullTime
	err := s.Scan(&j.ID, &j.Plugin, &j.Handler, &j.OwnerUID, &j.State, &j.Payload, &cursor, &result,
		&j.Progress, &j.Message, &j.LastError, &j.Attempts, &j.MaxAttempts, &j.Reclaims,
		&j.RunAfter, &j.LeaseOwner, &leaseUntil, &j.CreatedAt, &j.UpdatedAt, &started, &finished)
	if cursor != nil {
		j.Cursor = cursor
	}
	if result != nil {
		j.Result = result
	}
	if leaseUntil.Valid {
		j.LeaseUntil = leaseUntil.Time
	}
	if started.Valid {
		j.StartedAt = started.Time
	}
	if finished.Valid {
		j.FinishedAt = finished.Time
	}
	return j, err
}

func jsonOrNil(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (s *Store) Create(ctx context.Context, j Job) error {
	now := time.Now().UTC()
	if j.RunAfter.IsZero() {
		j.RunAfter = now
	}
	// DATETIME(3) rounds sub-millisecond values; truncate so a job created
	// with the same instant a worker polls is immediately due.
	j.RunAfter = j.RunAfter.Truncate(time.Millisecond)
	if j.CreatedAt.IsZero() {
		j.CreatedAt = now
	}
	if j.UpdatedAt.IsZero() {
		j.UpdatedAt = now
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO host_jobs (id, plugin, handler, owner_uid, state, payload, job_cursor, progress,
		 message, attempts, max_attempts, run_after, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		j.ID, j.Plugin, j.Handler, j.OwnerUID, j.State, j.Payload, jsonOrNil(j.Cursor),
		j.Progress, j.Message, j.Attempts, j.MaxAttempts, j.RunAfter, j.CreatedAt, j.UpdatedAt)
	return err
}

func (s *Store) Get(ctx context.Context, id string) (Job, error) {
	j, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM host_jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) List(ctx context.Context, plugin, state string, page, perPage int) ([]Job, int, error) {
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > 100 {
		perPage = 20
	}
	where, args := "1=1", []any{}
	if plugin != "" {
		where += " AND plugin=?"
		args = append(args, plugin)
	}
	if state != "" {
		where += " AND state=?"
		args = append(args, state)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM host_jobs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, perPage, dbx.Offset(page, perPage))
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+cols+` FROM host_jobs WHERE `+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]Job, 0, perPage)
	for rows.Next() {
		j, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, j)
	}
	return out, total, rows.Err()
}

// RecoverExpiredLeases settles cancellations abandoned by a dead worker.
// Running leases remain reclaimable by Claim, which counts each reclaim.
func (s *Store) RecoverExpiredLeases(ctx context.Context, now time.Time) error {
	now = now.UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE host_jobs SET state='cancelled', lease_owner='', lease_until=NULL,
 finished_at=?, updated_at=? WHERE state='cancelling' AND (lease_until IS NULL OR lease_until<=?)`, now, now, now)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	for range n {
		metrics.Jobs.Inc("cancelled")
	}
	return nil
}

// Claim leases one queued job, or reclaims a running job whose lease expired.
func (s *Store) Claim(ctx context.Context, worker string, now time.Time, lease time.Duration) (*Job, error) {
	now = now.UTC()
	// One claim predicate, reused verbatim by the SELECT (pick a candidate) and
	// the UPDATE (re-check it before writing): the guarded UPDATE, not a row
	// lock, is what makes the lease race-free per engine, so the two must not drift.
	claimable := `(state='queued' AND run_after<=?)
		     OR (state='running' AND (lease_until IS NULL OR lease_until<?))`
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	j, err := scan(tx.QueryRowContext(ctx,
		`SELECT `+cols+` FROM host_jobs
		  WHERE `+claimable+`
		  ORDER BY run_after LIMIT 1`, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reclaims := j.Reclaims
	if j.State == "running" {
		reclaims++
	}
	until := now.Add(lease)
	// The UPDATE's WHERE re-checks the row is still claimable: whichever worker
	// writes first flips state and pushes lease_until into the future, so every
	// later worker matches 0 rows. InnoDB/PostgreSQL read the latest committed
	// row for an UPDATE's WHERE and SQLite serialises writers, and a matched row
	// always changes (state or lease_until moves), so MySQL-changed, PG-matched
	// and SQLite-changed all report 1 for exactly one worker.
	res, err := tx.ExecContext(ctx,
		`UPDATE host_jobs SET state='running', lease_owner=?, lease_until=?,
		 reclaims=?, started_at=COALESCE(started_at,?), updated_at=?
		 WHERE id=? AND (`+claimable+`)`,
		worker, until, reclaims, now, now, j.ID, now, now)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	j.State, j.LeaseOwner, j.LeaseUntil, j.Reclaims = "running", worker, until, reclaims
	return &j, nil
}

// SaveStep persists the cursor and releases the lease so the next tick can
// claim the job again. Production leases last 90s, while a single handler
// step has at most 30s. Only abandoned work needs to wait for lease expiry.
// delay lets a plugin space upstream calls without blocking its VM.
func (s *Store) SaveStep(ctx context.Context, id, worker string, cursor []byte, progress int, message string, delay time.Duration) (bool, error) {
	if delay < 0 {
		delay = 0
	}
	if delay > time.Minute {
		delay = time.Minute
	}
	now := time.Now().UTC()
	runAfter := now.Add(delay).Truncate(time.Millisecond)
	res, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET job_cursor=?, progress=?, message=?, state='queued',
		 run_after=?, attempts=0, last_error='', lease_owner='', lease_until=NULL, updated_at=?
		 WHERE id=? AND state='running' AND lease_owner=?`,
		jsonOrNil(cursor), progress, message, runAfter, now, id, worker)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) Finish(ctx context.Context, id, worker string, result []byte) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state='done', result=?, progress=100, lease_owner='', lease_until=NULL,
		 finished_at=?, updated_at=? WHERE id=? AND state='running' AND lease_owner=?`,
		jsonOrNil(result), now, now, id, worker)
	if err != nil {
		return err
	}
	recordTransition(res, "done")
	return nil
}

func (s *Store) MarkCancelled(ctx context.Context, id, worker string) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state='cancelled', lease_owner='', lease_until=NULL,
		 finished_at=?, updated_at=? WHERE id=? AND state IN ('running','cancelling') AND lease_owner=?`,
		now, now, id, worker)
	if err != nil {
		return err
	}
	recordTransition(res, "cancelled")
	return nil
}

// SettleCancellation closes the race between an operator request and a
// worker's guarded Finish, Fail, Requeue or SaveStep. An old lease owner
// cannot affect a resumed or reclaimed job.
func (s *Store) SettleCancellation(ctx context.Context, id, worker string) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE host_jobs SET state='cancelled', lease_owner='', lease_until=NULL,
 finished_at=?, updated_at=? WHERE id=? AND state='cancelling' AND lease_owner=?`, now, now, id, worker)
	if err != nil {
		return err
	}
	recordTransition(res, "cancelled")
	return nil
}

// recordTransition counts a terminal state change only when the UPDATE
// actually moved a row: a WHERE clause that matched nothing changed nothing,
// and a counter that says otherwise draws a completion rate that never
// happened. The retry path of Fail never reaches here.
func recordTransition(res sql.Result, outcome string) {
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return
	}
	metrics.Jobs.Inc(outcome)
}

// Fail retries with exponential backoff, then marks failed.
func (s *Store) Fail(ctx context.Context, id, worker string, cause error, attempts, maxAttempts int) error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	now := time.Now().UTC()
	if attempts < maxAttempts {
		backoff := time.Duration(1<<uint(attempts)) * 2 * time.Second
		_, err := s.db.ExecContext(ctx,
			`UPDATE host_jobs SET state='queued', attempts=?, last_error=?, run_after=?,
			 lease_owner='', lease_until=NULL, updated_at=?
			 WHERE id=? AND state='running' AND lease_owner=?`,
			attempts, msg, now.Add(backoff), now, id, worker)
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state='failed', attempts=?, last_error=?, lease_owner='', lease_until=NULL,
		 finished_at=?, updated_at=? WHERE id=? AND state='running' AND lease_owner=?`,
		attempts, msg, now, now, id, worker)
	if err != nil {
		return err
	}
	recordTransition(res, "failed") // the retry leg above returned already
	return nil
}

func (s *Store) RequestCancel(ctx context.Context, id string) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state=CASE WHEN state IN ('queued','paused') THEN 'cancelled' ELSE 'cancelling' END,
		 updated_at=? WHERE id=? AND state IN ('queued','running','paused')`, now, id)
	return err
}

// Resumable reports whether Resume accepts a job currently in state. It is
// the Go mirror of Resume's WHERE clause so callers can check the job before
// deciding whether a resume is possible at all.
func Resumable(state string) bool {
	switch state {
	case "cancelled", "failed", "paused", "cancelling":
		return true
	}
	return false
}

func (s *Store) Resume(ctx context.Context, id string) error {
	// Scheduling columns must be written from the same clock the worker
	// compares against. SQL clock functions follow the DB session time zone; on
	// a +08 database that put a resumed job 8h into the future.
	now := time.Now().UTC()
	runAfter := now.Truncate(time.Millisecond)
	res, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state='queued', run_after=?, attempts=0, lease_owner='', lease_until=NULL,
		 updated_at=? WHERE id=? AND state IN ('cancelled','failed','paused','cancelling')`, runAfter, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PurgePlugin supports standalone hosts with a queue but no platform store.
// The SQL platform deletes these rows with the rest of the plugin's data.
func (s *Store) PurgePlugin(ctx context.Context, plugin string) error {
	_, err := s.db.Statements(ctx).ExecContext(ctx, "DELETE FROM host_jobs WHERE plugin=?", plugin)
	return err
}

// DeleteFailed removes one dead-letter job. Only state='failed' rows can be
// deleted: queued or running work has to be cancelled first so the row and the
// runner agree, and finished rows are history, not dead letters.
func (s *Store) DeleteFailed(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM host_jobs WHERE id=? AND state='failed'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var state string
	err = s.db.QueryRowContext(ctx, `SELECT state FROM host_jobs WHERE id=?`, id).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return ErrNotFailed
}

// RetryFailedBefore requeues every dead-letter job last updated at or before
// before, resetting attempts and the failure fields while keeping the cursor
// and progress so the job continues where it failed. A job whose plugin is
// not loaded would only be claimed and requeued on every tick (jobs_worker.go),
// so a non-nil onlyPlugins restricts the batch to the loaded ones; nil means
// no filter.
func (s *Store) RetryFailedBefore(ctx context.Context, before time.Time, onlyPlugins []string) (int64, error) {
	if onlyPlugins != nil && len(onlyPlugins) == 0 {
		return 0, nil
	}
	now := time.Now().UTC()
	runAfter := now.Truncate(time.Millisecond)
	q := `UPDATE host_jobs SET state='queued', run_after=?, attempts=0, last_error='', message='',
	 lease_owner='', lease_until=NULL, finished_at=NULL, updated_at=?
	 WHERE state='failed' AND updated_at<=?`
	args := []any{runAfter, now, before.UTC()}
	if onlyPlugins != nil {
		q += ` AND plugin IN (` + strings.TrimSuffix(strings.Repeat("?,", len(onlyPlugins)), ",") + `)`
		for _, p := range onlyPlugins {
			args = append(args, p)
		}
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// DeleteFailedBefore removes every dead-letter job last updated at or before
// before.
func (s *Store) DeleteFailedBefore(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM host_jobs WHERE state='failed' AND updated_at<=?`, before.UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) PausePlugin(ctx context.Context, plugin string) error {
	now := time.Now().UTC()
	_, err := s.db.Statements(ctx).ExecContext(ctx,
		`UPDATE host_jobs SET state='paused', updated_at=? WHERE plugin=? AND state='queued'`, now, plugin)
	return err
}

const HandlerUnavailable = "plugin handler unavailable. Restore a compatible version to resume."

// ParkClaim releases an unavailable handler's lease without reopening the
// claim window or spending an attempt. Cancellation still wins the race.
func (s *Store) ParkClaim(ctx context.Context, id, worker string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE host_jobs SET state='paused', last_error=?, lease_owner='', lease_until=NULL,
		updated_at=? WHERE id=? AND state='running' AND lease_owner=?`, HandlerUnavailable, time.Now().UTC(), id, worker)
	return err
}

// ReconcileHandlers uses the actual installed job VM's registrations.
// During activation this participates in the same transaction as metadata.
func (s *Store) ReconcileHandlers(ctx context.Context, plugin string, handlers []string) error {
	now := time.Now().UTC()
	stmt := s.db.Statements(ctx)
	where := " WHERE plugin=? AND state IN ('queued','paused')"
	args := []any{HandlerUnavailable, now, plugin}
	if len(handlers) > 0 {
		where += " AND handler NOT IN " + dialect.Placeholders(len(handlers))
		for _, name := range handlers {
			args = append(args, name)
		}
	}
	if _, err := stmt.ExecContext(ctx, `UPDATE host_jobs SET state='paused', last_error=?, updated_at=?`+where, args...); err != nil || len(handlers) == 0 {
		return err
	}
	resume := []any{now.Truncate(time.Millisecond), now, HandlerUnavailable, plugin}
	resume = append(resume, args[3:]...)
	_, err := stmt.ExecContext(ctx, `UPDATE host_jobs SET state='queued', run_after=?, updated_at=?,
		last_error=CASE WHEN last_error=? THEN NULL ELSE last_error END
		WHERE plugin=? AND state='paused' AND handler IN `+dialect.Placeholders(len(handlers)), resume...)
	return err
}

// ResumePausedByPlugin requeues jobs parked by Disable when the plugin comes
// back. Without it disabled→enabled left every queued job paused forever.
func (s *Store) ResumePausedByPlugin(ctx context.Context, plugin string) error {
	now := time.Now().UTC()
	runAfter := now.Truncate(time.Millisecond)
	_, err := s.db.Statements(ctx).ExecContext(ctx,
		`UPDATE host_jobs SET state='queued', run_after=?, updated_at=?
		 WHERE plugin=? AND state='paused'`, runAfter, now, plugin)
	return err
}

// Requeue releases a lease without consuming an attempt (plugin not loaded
// yet, host shutting down, etc.).
func (s *Store) Requeue(ctx context.Context, id, worker string) error {
	now := time.Now().UTC()
	runAfter := now.Truncate(time.Millisecond)
	_, err := s.db.ExecContext(ctx,
		`UPDATE host_jobs SET state='queued', run_after=?, lease_owner='', lease_until=NULL,
		 updated_at=? WHERE id=? AND state='running' AND lease_owner=?`, runAfter, now, id, worker)
	return err
}
