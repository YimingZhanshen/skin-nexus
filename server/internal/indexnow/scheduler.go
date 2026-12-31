// scheduler.go: the submit ledger's dispatcher. PushNow enqueues URLs then
// attempts them immediately; AttemptDue retries rows that are due; the main
// goroutine calls AttemptDue on a timer. The client stays a pure HTTP client —
// all persistence goes through the Ledger interface (implemented by
// store.Mysql as indexnow.Ledger).
package indexnow

import (
	"context"
	"log/slog"
	"strconv"
	"time"
)

// Ledger statuses stored in indexnow_submissions.status.
const (
	StatusPending = "pending"
	StatusOK      = "ok"
	StatusFailed  = "failed"
)

// MaxAttempts caps one submission's automatic retries: after the fifth failed
// attempt the row stays failed with no next_attempt_at until an operator
// requeues it.
const MaxAttempts = 5

// DefaultSweepLimit bounds how many due rows one scheduler tick attempts.
const DefaultSweepLimit = 200

// retryBackoff is the wait after the Nth failed attempt (1-based). Only the
// first MaxAttempts-1 entries elapse before the terminal failure; the last
// entry clamps the helper for callers beyond the cap.
var retryBackoff = []time.Duration{
	time.Minute,
	5 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
	6 * time.Hour,
}

// RetryDelay returns the wait after the given number of failed attempts.
func RetryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > len(retryBackoff) {
		attempts = len(retryBackoff)
	}
	return retryBackoff[attempts-1]
}

// Submission is one due row handed to the dispatcher by the ledger.
type Submission struct {
	ID       int64
	URL      string
	Attempts int
}

// Ledger is the persistence port the dispatcher writes through.
type Ledger interface {
	EnqueueIndexNow(ctx context.Context, urls []string, now time.Time) (int, error)
	DueIndexNowSubmissions(ctx context.Context, now time.Time, limit int) ([]Submission, error)
	MarkIndexNowSuccess(ctx context.Context, url string, httpStatus int, now time.Time) error
	MarkIndexNowFailure(ctx context.Context, url string, httpStatus int, lastErr string, nextAttemptAt time.Time, terminal bool, now time.Time) error
}

// Dispatcher records submissions in the ledger and talks to the engine.
type Dispatcher struct {
	Client     *Client
	Ledger     Ledger
	Now        func() time.Time // test seam; nil = time.Now
	BatchSize  int              // test seam; <=0 = MaxBatch
	SweepLimit int              // test seam; <=0 = DefaultSweepLimit
	MaxTries   int              // test seam; <=0 = MaxAttempts
}

// NewDispatcher wires a client to its ledger.
func NewDispatcher(c *Client, l Ledger) *Dispatcher {
	return &Dispatcher{Client: c, Ledger: l}
}

func (d *Dispatcher) now() time.Time {
	if d != nil && d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *Dispatcher) batchSize() int {
	if d != nil && d.BatchSize > 0 {
		return d.BatchSize
	}
	return MaxBatch
}

func (d *Dispatcher) sweepLimit() int {
	if d != nil && d.SweepLimit > 0 {
		return d.SweepLimit
	}
	return DefaultSweepLimit
}

func (d *Dispatcher) maxTries() int {
	if d != nil && d.MaxTries > 0 {
		return d.MaxTries
	}
	return MaxAttempts
}

// Ready reports whether submissions would actually leave the box: the panel
// toggle is on, the key is well-formed, and a ledger is wired.
func (d *Dispatcher) Ready() bool {
	return d != nil && d.Ledger != nil && d.Client != nil && d.Client.Ready()
}

// PushNow records urls in the ledger and attempts them immediately with the
// given batch size, returning the same per-batch counts as Client.Submit.
// Failed rows stay scheduled for the retry sweep instead of disappearing.
func (d *Dispatcher) PushNow(ctx context.Context, urls []string, batchSize int) (acceptedBatches, failedBatches, firstFailStatus int) {
	if !d.Ready() || len(urls) == 0 {
		return 0, 0, 0
	}
	if batchSize <= 0 {
		batchSize = d.batchSize()
	}
	now := d.now()
	if _, err := d.Ledger.EnqueueIndexNow(ctx, urls, now); err != nil {
		// A ledger write failure must not swallow the notification itself;
		// the attempt still leaves, it just cannot be recorded.
		slog.Warn("indexnow: enqueue", "error", err)
	}
	items := make([]Submission, len(urls))
	for i, u := range urls {
		items[i] = Submission{URL: u}
	}
	accepted, failed, first, _ := d.send(ctx, items, batchSize, now)
	return accepted, failed, first
}

// PushAsync records urls and attempts them on a bounded background goroutine —
// request handlers must not wait on a search engine. Inactive dispatchers do
// nothing, not even a ledger write.
func (d *Dispatcher) PushAsync(urls []string) {
	if !d.Ready() || len(urls) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		d.PushNow(ctx, urls, d.batchSize())
	}()
}

// Kick starts one retry sweep on a bounded background goroutine (used after an
// operator requeues failed rows, so they do not wait for the next tick).
func (d *Dispatcher) Kick() {
	if !d.Ready() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, _, _, err := d.AttemptDue(ctx); err != nil {
			slog.Warn("indexnow: retry sweep", "error", err)
		}
	}()
}

// AttemptDue submits every row whose next_attempt_at has arrived (pending or
// failed, attempts < MaxAttempts). It does nothing while the switch is off.
func (d *Dispatcher) AttemptDue(ctx context.Context) (attempted, accepted, failed int, err error) {
	if !d.Ready() {
		return 0, 0, 0, nil
	}
	now := d.now()
	rows, err := d.Ledger.DueIndexNowSubmissions(ctx, now, d.sweepLimit())
	if err != nil {
		return 0, 0, 0, err
	}
	if len(rows) == 0 {
		return 0, 0, 0, nil
	}
	accepted, failed, _, sendErr := d.send(ctx, rows, d.batchSize(), now)
	return len(rows), accepted, failed, sendErr
}

// send submits items in chunks and writes each chunk's outcome back to the
// ledger. It returns per-batch counts and the first HTTP failure status.
func (d *Dispatcher) send(ctx context.Context, items []Submission, batchSize int, now time.Time) (accepted, failed, firstFailStatus int, err error) {
	urls := make([]string, len(items))
	for i := range items {
		urls[i] = items[i].URL
	}
	results := d.Client.SubmitResults(ctx, urls, batchSize)
	if len(results) == 0 {
		return 0, 0, 0, nil
	}
	maxTries := d.maxTries()
	for bi, res := range results {
		start := bi * batchSize
		if start >= len(items) {
			break
		}
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		if res.Accepted() {
			accepted++
			for _, it := range items[start:end] {
				if lerr := d.Ledger.MarkIndexNowSuccess(ctx, it.URL, res.Status, now); lerr != nil {
					slog.Warn("indexnow: mark ok", "error", lerr)
					err = lerr
				}
			}
			continue
		}
		failed++
		if res.Status >= 300 && firstFailStatus == 0 {
			firstFailStatus = res.Status
		}
		msg := "request failed"
		if res.Err != nil {
			msg = res.Err.Error()
		} else if res.Status > 0 {
			msg = "HTTP " + strconv.Itoa(res.Status)
		}
		for _, it := range items[start:end] {
			tries := it.Attempts + 1
			terminal := tries >= maxTries
			var next time.Time
			if !terminal {
				next = now.Add(RetryDelay(tries))
			}
			if lerr := d.Ledger.MarkIndexNowFailure(ctx, it.URL, res.Status, msg, next, terminal, now); lerr != nil {
				slog.Warn("indexnow: mark failed", "error", lerr)
				err = lerr
			}
		}
	}
	return accepted, failed, firstFailStatus, err
}
