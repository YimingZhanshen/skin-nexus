package indexnow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"
)

type memRow struct {
	url        string
	status     string
	attempts   int
	lastStatus int
	lastErr    string
	next       time.Time
}

// memLedger is an in-memory Ledger with the same due/terminal rules as the SQL
// one; tests here prove dispatcher behaviour (batching, backoff, switch-off),
// while store tests prove the SQL.
type memLedger struct {
	mu    sync.Mutex
	rows  map[string]*memRow
	order []string
}

func newMemLedger() *memLedger { return &memLedger{rows: map[string]*memRow{}} }

func (l *memLedger) EnqueueIndexNow(_ context.Context, urls []string, now time.Time) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, u := range urls {
		if u == "" {
			continue
		}
		if _, ok := l.rows[u]; !ok {
			l.order = append(l.order, u)
		}
		l.rows[u] = &memRow{url: u, status: StatusPending, next: now}
		n++
	}
	return n, nil
}

func (l *memLedger) DueIndexNowSubmissions(_ context.Context, now time.Time, limit int) ([]Submission, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var due []Submission
	for _, u := range l.order {
		r := l.rows[u]
		if r == nil {
			continue
		}
		if r.status != StatusPending && r.status != StatusFailed {
			continue
		}
		if r.next.IsZero() || r.next.After(now) || r.attempts >= MaxAttempts {
			continue
		}
		due = append(due, Submission{URL: r.url, Attempts: r.attempts})
	}
	sort.SliceStable(due, func(i, j int) bool {
		return l.rows[due[i].URL].next.Before(l.rows[due[j].URL].next)
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	return due, nil
}

func (l *memLedger) MarkIndexNowSuccess(_ context.Context, url string, httpStatus int, _ time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.rows[url]; r != nil {
		r.attempts++
		r.status = StatusOK
		r.lastStatus = httpStatus
		r.lastErr = ""
		r.next = time.Time{}
	}
	return nil
}

func (l *memLedger) MarkIndexNowFailure(_ context.Context, url string, httpStatus int, lastErr string, next time.Time, terminal bool, _ time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.rows[url]; r != nil {
		r.attempts++
		r.status = StatusFailed
		r.lastStatus = httpStatus
		r.lastErr = lastErr
		if terminal || next.IsZero() {
			r.next = time.Time{}
		} else {
			r.next = next
		}
	}
	return nil
}

func (l *memLedger) row(url string) memRow {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.rows[url]; r != nil {
		return *r
	}
	return memRow{}
}

func (l *memLedger) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.rows)
}

func TestRetryDelaySchedule(t *testing.T) {
	for _, tc := range []struct {
		attempts int
		want     time.Duration
	}{
		{0, time.Minute}, {1, time.Minute}, {2, 5 * time.Minute}, {3, 30 * time.Minute},
		{4, 2 * time.Hour}, {5, 6 * time.Hour}, {9, 6 * time.Hour},
	} {
		if got := RetryDelay(tc.attempts); got != tc.want {
			t.Errorf("RetryDelay(%d) = %v, want %v", tc.attempts, got, tc.want)
		}
	}
}

func TestDispatcherPushNowRecordsSuccessAndFailure(t *testing.T) {
	seq := &statusSequence{codes: []int{200, 500}}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	led := newMemLedger()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	d := &Dispatcher{Client: activeClient(srv.URL), Ledger: led, Now: func() time.Time { return now }}

	accepted, failed, first := d.PushNow(context.Background(), testURLs(25), 10)
	if accepted != 2 || failed != 1 || first != 500 {
		t.Fatalf("PushNow = %d accepted, %d failed, first %d; want 2/1/500", accepted, failed, first)
	}
	got := seq.urls()
	if len(got) != 3 || len(got[0]) != 10 || len(got[1]) != 10 || len(got[2]) != 5 {
		t.Fatalf("batches = %v, want 10/10/5", got)
	}
	all := testURLs(25)
	// Batch 1 (1-10) accepted, batch 2 (11-20) rejected, batch 3 (21-25)
	// accepted after the codes run out.
	for i, u := range all {
		r := led.row(u)
		if i >= 10 && i < 20 {
			if r.status != StatusFailed || r.attempts != 1 || r.lastStatus != 500 || r.lastErr != "HTTP 500" {
				t.Fatalf("failed row %s = %+v", u, r)
			}
			if !r.next.Equal(now.Add(time.Minute)) {
				t.Fatalf("failed row %s next = %v, want %v", u, r.next, now.Add(time.Minute))
			}
			continue
		}
		if r.status != StatusOK || r.attempts != 1 || r.lastStatus != 200 || r.lastErr != "" || !r.next.IsZero() {
			t.Fatalf("ok row %s = %+v", u, r)
		}
	}
	if led.len() != 25 {
		t.Fatalf("ledger rows = %d, want 25", led.len())
	}
}

func TestAttemptDueRetriesBackoffUntilTerminal(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	led := newMemLedger()
	clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	d := &Dispatcher{Client: activeClient(srv.URL), Ledger: led, Now: func() time.Time { return clock }}
	u := "https://skins.example.com/skinlib/1"
	if _, err := led.EnqueueIndexNow(context.Background(), []string{u}, clock); err != nil {
		t.Fatal(err)
	}

	wantWaits := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		attempted, accepted, failed, err := d.AttemptDue(context.Background())
		if err != nil || attempted != 1 || accepted != 0 || failed != 1 {
			t.Fatalf("attempt %d: AttemptDue = %d/%d/%d err=%v", attempt, attempted, accepted, failed, err)
		}
		r := led.row(u)
		if r.attempts != attempt || r.status != StatusFailed || r.lastStatus != 500 || r.lastErr != "HTTP 500" {
			t.Fatalf("attempt %d: row = %+v", attempt, r)
		}
		if attempt == MaxAttempts {
			if !r.next.IsZero() {
				t.Fatalf("terminal row kept next_attempt_at = %v", r.next)
			}
			break
		}
		want := clock.Add(wantWaits[attempt-1])
		if !r.next.Equal(want) {
			t.Fatalf("attempt %d: next = %v, want %v", attempt, r.next, want)
		}
		// Not due before the backoff deadline: no request leaves.
		if attempted, _, _, _ := d.AttemptDue(context.Background()); attempted != 0 {
			t.Fatalf("attempt %d: row retried before its backoff", attempt)
		}
		clock = want
	}
	clock = clock.Add(48 * time.Hour)
	if attempted, _, _, err := d.AttemptDue(context.Background()); err != nil || attempted != 0 {
		t.Fatalf("terminal row retried: attempted=%d err=%v", attempted, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != MaxAttempts {
		t.Fatalf("engine requests = %d, want %d (one per attempt, none after terminal)", requests, MaxAttempts)
	}
}

func TestAttemptDueMarksSuccessAfterRetry(t *testing.T) {
	seq := &statusSequence{codes: []int{503, 200}}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	led := newMemLedger()
	clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	d := &Dispatcher{Client: activeClient(srv.URL), Ledger: led, Now: func() time.Time { return clock }}
	u := "https://skins.example.com/skinlib/2"
	if _, err := led.EnqueueIndexNow(context.Background(), []string{u}, clock); err != nil {
		t.Fatal(err)
	}
	if _, _, failed, err := d.AttemptDue(context.Background()); err != nil || failed != 1 {
		t.Fatalf("first attempt failed=%d err=%v", failed, err)
	}
	clock = clock.Add(time.Minute)
	attempted, accepted, failed, err := d.AttemptDue(context.Background())
	if err != nil || attempted != 1 || accepted != 1 || failed != 0 {
		t.Fatalf("retry = %d/%d/%d err=%v, want 1/1/0", attempted, accepted, failed, err)
	}
	r := led.row(u)
	if r.status != StatusOK || r.attempts != 2 || r.lastStatus != 200 || r.lastErr != "" || !r.next.IsZero() {
		t.Fatalf("row after retry = %+v", r)
	}
	if later, _, _, _ := d.AttemptDue(context.Background()); later != 0 {
		t.Fatalf("ok row retried: %d", later)
	}
}

func TestAttemptDuePartialBatches(t *testing.T) {
	seq := &statusSequence{codes: []int{500, 200}}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	led := newMemLedger()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	d := &Dispatcher{Client: activeClient(srv.URL), Ledger: led, Now: func() time.Time { return now }}
	urls := testURLs(15)
	if _, err := led.EnqueueIndexNow(context.Background(), urls, now); err != nil {
		t.Fatal(err)
	}
	attempted, accepted, failed, err := d.AttemptDue(context.Background())
	if err != nil || attempted != 15 || accepted != 1 || failed != 1 {
		t.Fatalf("AttemptDue = %d/%d/%d err=%v, want 15/1/1", attempted, accepted, failed, err)
	}
	got := seq.urls()
	if len(got) != 2 || len(got[0]) != MaxBatch || len(got[1]) != 5 {
		t.Fatalf("batches = %v, want 10/5", got)
	}
	for _, u := range urls[:10] {
		if r := led.row(u); r.status != StatusFailed || r.attempts != 1 || r.lastStatus != 500 || !r.next.Equal(now.Add(time.Minute)) {
			t.Fatalf("first-chunk row %s = %+v", u, r)
		}
	}
	for _, u := range urls[10:] {
		if r := led.row(u); r.status != StatusOK || r.attempts != 1 || r.lastStatus != 200 {
			t.Fatalf("second-chunk row %s = %+v", u, r)
		}
	}
}

// The feature switch is the privacy promise: while it is off, neither a push
// nor the retry sweep may write the ledger or talk to the engine.
func TestDispatcherDisabledSendsAndWritesNothing(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
	}))
	defer srv.Close()
	led := newMemLedger()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if _, err := led.EnqueueIndexNow(context.Background(), []string{"https://skins.example.com/skinlib/9"}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	client := activeClient(srv.URL)
	client.Enabled = func() bool { return false }
	d := &Dispatcher{Client: client, Ledger: led, Now: func() time.Time { return now }}

	if d.Ready() {
		t.Fatal("disabled dispatcher reports Ready")
	}
	if a, f, s := d.PushNow(context.Background(), []string{"https://skins.example.com/skinlib/1"}, 10); a != 0 || f != 0 || s != 0 {
		t.Fatalf("disabled PushNow = %d/%d/%d, want zeros", a, f, s)
	}
	d.PushAsync([]string{"https://skins.example.com/skinlib/2"})
	d.Kick()
	if attempted, _, _, err := d.AttemptDue(context.Background()); err != nil || attempted != 0 {
		t.Fatalf("disabled AttemptDue attempted=%d err=%v", attempted, err)
	}
	// Give any stray goroutine a moment to misbehave.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if requests != 0 {
		t.Fatalf("disabled dispatcher sent %d requests", requests)
	}
	if led.len() != 1 {
		t.Fatalf("disabled dispatcher wrote ledger rows: len=%d", led.len())
	}
	if r := led.row("https://skins.example.com/skinlib/9"); r.status != StatusPending || r.attempts != 0 || !r.next.Equal(now.Add(-time.Hour)) {
		t.Fatalf("disabled sweep touched the pending row: %+v", r)
	}
}

// Ledger first: the row exists before the request leaves, and the async push
// marks it ok when the engine answers.
func TestPushAsyncEnqueuesBeforeSubmitting(t *testing.T) {
	led := newMemLedger()
	rowPresentAtRequest := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URLList []string `json:"urlList"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		present := len(payload.URLList) > 0 && led.row(payload.URLList[0]).status == StatusPending
		select {
		case rowPresentAtRequest <- present:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := &Dispatcher{Client: activeClient(srv.URL), Ledger: led}
	u := "https://skins.example.com/skinlib/5"
	d.PushAsync([]string{u})
	select {
	case present := <-rowPresentAtRequest:
		if !present {
			t.Fatal("request reached the engine before the ledger row existed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("async push delivered nothing within 2s")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r := led.row(u); r.status == StatusOK {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("row not marked ok after async push: %+v", led.row(u))
}
