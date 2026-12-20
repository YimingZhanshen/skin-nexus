package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/indexnow"
)

func TestIndexNowEnqueueAndMarks(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	u1 := "https://skin.test/skinlib/1?hl=zh-CN"
	u2 := "https://skin.test/skinlib/2?hl=zh-CN"

	n, err := st.EnqueueIndexNow(ctx, []string{u1, u2, u1, ""}, t0)
	if err != nil || n != 2 {
		t.Fatalf("EnqueueIndexNow = %d, %v; want 2 (dedupe + skip empty)", n, err)
	}
	counts, err := st.CountIndexNowSubmissions(ctx)
	if err != nil || counts.Pending != 2 || counts.OK != 0 || counts.Failed != 0 {
		t.Fatalf("counts after enqueue = %+v, %v", counts, err)
	}
	rows, total, err := st.ListIndexNowSubmissions(ctx, indexnow.StatusPending, 1, 10)
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("pending list = %d rows (total %d, err %v)", len(rows), total, err)
	}
	for _, r := range rows {
		if r.Attempts != 0 || r.NextAttemptAt == nil || !r.NextAttemptAt.Equal(t0) || r.LastError != "" || r.LastHTTPStatus != 0 {
			t.Errorf("fresh pending row = %+v", r)
		}
	}

	if err := st.MarkIndexNowSuccess(ctx, u1, 202, t0); err != nil {
		t.Fatalf("MarkIndexNowSuccess: %v", err)
	}
	ok, _, err := st.ListIndexNowSubmissions(ctx, indexnow.StatusOK, 1, 10)
	if err != nil || len(ok) != 1 {
		t.Fatalf("ok list = %+v, %v", ok, err)
	}
	if ok[0].URL != u1 || ok[0].Attempts != 1 || ok[0].LastHTTPStatus != 202 || ok[0].NextAttemptAt != nil || ok[0].LastError != "" {
		t.Errorf("ok row = %+v, want attempts 1, 202, no next attempt", ok[0])
	}

	longErr := strings.Repeat("e", 300)
	next := t0.Add(time.Minute)
	if err := st.MarkIndexNowFailure(ctx, u2, 500, longErr, next, false, t0); err != nil {
		t.Fatalf("MarkIndexNowFailure: %v", err)
	}
	failed, _, err := st.ListIndexNowSubmissions(ctx, indexnow.StatusFailed, 1, 10)
	if err != nil || len(failed) != 1 {
		t.Fatalf("failed list = %+v, %v", failed, err)
	}
	if failed[0].Attempts != 1 || failed[0].LastHTTPStatus != 500 || len(failed[0].LastError) != 255 || failed[0].NextAttemptAt == nil || !failed[0].NextAttemptAt.Equal(next) {
		t.Errorf("failed row = %+v, want attempts 1, 500, truncated error, next %v", failed[0], next)
	}

	// A fresh event resets the whole row to pending, attempts back to zero.
	if n, err := st.EnqueueIndexNow(ctx, []string{u1, u2}, t0.Add(2*time.Second)); err != nil || n != 2 {
		t.Fatalf("re-enqueue = %d, %v", n, err)
	}
	counts, _ = st.CountIndexNowSubmissions(ctx)
	if counts.Pending != 2 || counts.OK != 0 || counts.Failed != 0 {
		t.Fatalf("counts after re-enqueue = %+v, want 2 pending", counts)
	}
}

func TestIndexNowDueWindowsAndRetry(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	u1 := "https://skin.test/skinlib/10?hl=zh-CN"
	u2 := "https://skin.test/skinlib/11?hl=zh-CN"
	if _, err := st.EnqueueIndexNow(ctx, []string{u1, u2}, t0); err != nil {
		t.Fatal(err)
	}

	// Due now: both pending rows.
	due, err := st.DueIndexNowSubmissions(ctx, t0, 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("due at t0 = %+v, %v", due, err)
	}
	if due[0].URL != u1 || due[1].URL != u2 || due[0].Attempts != 0 {
		t.Fatalf("due order = %+v", due)
	}
	if lim, _ := st.DueIndexNowSubmissions(ctx, t0, 1); len(lim) != 1 {
		t.Fatalf("limit ignored: %d rows", len(lim))
	}

	// Walk the retry schedule for u1: after each failure the row leaves the
	// due set until its backoff deadline and stops at MaxAttempts.
	now := t0
	next := t0.Add(indexnow.RetryDelay(1))
	if err := st.MarkIndexNowFailure(ctx, u1, 500, "HTTP 500", next, false, now); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.DueIndexNowSubmissions(ctx, now, 10); len(due) != 1 || due[0].URL != u2 {
		t.Fatalf("due before backoff = %+v, want only u2", due)
	}
	for attempts := 2; attempts <= indexnow.MaxAttempts; attempts++ {
		now = next
		due, err := st.DueIndexNowSubmissions(ctx, now, 10)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range due {
			if d.URL == u1 {
				found = true
				if d.Attempts != attempts-1 {
					t.Fatalf("u1 attempts = %d, want %d", d.Attempts, attempts-1)
				}
			}
		}
		if !found {
			t.Fatalf("u1 not due at %v for attempt %d (due=%+v)", now, attempts, due)
		}
		terminal := attempts == indexnow.MaxAttempts
		next = now.Add(indexnow.RetryDelay(attempts))
		if terminal {
			next = time.Time{}
		}
		if err := st.MarkIndexNowFailure(ctx, u1, 503, "HTTP 503", next, terminal, now); err != nil {
			t.Fatal(err)
		}
	}
	// Terminal failure: never due again, even far in the future.
	later, err := st.DueIndexNowSubmissions(ctx, now.Add(24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range later {
		if d.URL == u1 {
			t.Fatalf("terminal row still due: %+v", d)
		}
	}
	rows, _, _ := st.ListIndexNowSubmissions(ctx, indexnow.StatusFailed, 1, 10)
	if len(rows) != 1 || rows[0].Attempts != indexnow.MaxAttempts || rows[0].NextAttemptAt != nil {
		t.Fatalf("terminal row = %+v, want attempts=%d and no next attempt", rows, indexnow.MaxAttempts)
	}

	// Mark the other row ok, then retry-failed requeues only the failed rows.
	if err := st.MarkIndexNowSuccess(ctx, u2, 200, now); err != nil {
		t.Fatal(err)
	}
	requeued, err := st.RetryFailedIndexNow(ctx, now.Add(time.Hour))
	if err != nil || requeued != 1 {
		t.Fatalf("RetryFailedIndexNow = %d, %v; want 1", requeued, err)
	}
	counts, _ := st.CountIndexNowSubmissions(ctx)
	if counts.OK != 1 || counts.Pending != 1 || counts.Failed != 0 {
		t.Fatalf("counts after retry = %+v, want 1 ok / 1 pending", counts)
	}
	rows, _, _ = st.ListIndexNowSubmissions(ctx, indexnow.StatusPending, 1, 10)
	if len(rows) != 1 || rows[0].URL != u1 || rows[0].Attempts != 0 || rows[0].NextAttemptAt == nil {
		t.Fatalf("requeued row = %+v, want u1 pending with attempts 0", rows)
	}
}

func TestIndexNowListPagingAndPurge(t *testing.T) {
	st := openSQLiteStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	urls := []string{
		"https://skin.test/skinlib/20?hl=zh-CN",
		"https://skin.test/skinlib/21?hl=zh-CN",
		"https://skin.test/skinlib/22?hl=zh-CN",
	}
	if _, err := st.EnqueueIndexNow(ctx, urls, t0); err != nil {
		t.Fatal(err)
	}
	// Distinct updated_at so the newest-first order is unambiguous.
	if err := st.MarkIndexNowSuccess(ctx, urls[0], 200, t0.Add(1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkIndexNowSuccess(ctx, urls[1], 200, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkIndexNowFailure(ctx, urls[2], 500, "HTTP 500", t0.Add(5*time.Minute), false, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}

	page1, total, err := st.ListIndexNowSubmissions(ctx, "", 1, 2)
	if err != nil || total != 3 || len(page1) != 2 {
		t.Fatalf("page 1 = %d rows (total %d, err %v)", len(page1), total, err)
	}
	if page1[0].URL != urls[2] || page1[1].URL != urls[1] {
		t.Fatalf("newest-first order broken: %+v", page1)
	}
	page2, _, err := st.ListIndexNowSubmissions(ctx, "", 2, 2)
	if err != nil || len(page2) != 1 || page2[0].URL != urls[0] {
		t.Fatalf("page 2 = %+v, %v", page2, err)
	}
	// Unknown status behaves as "all"; oversized/zero sizes clamp.
	if rows, total, _ := st.ListIndexNowSubmissions(ctx, "bogus", 1, 0); total != 3 || len(rows) != 3 {
		t.Fatalf("bogus status / default size = %d rows of %d", len(rows), total)
	}

	// Only ok rows older than the cutoff are purged; recent ok and failed stay.
	cutoff := t0.Add(90 * 24 * time.Hour)
	if n, err := st.PurgeIndexNowSubmissions(ctx, cutoff); err != nil || n != 2 {
		t.Fatalf("PurgeIndexNowSubmissions = %d, %v; want 2 old ok rows", n, err)
	}
	left, total, _ := st.ListIndexNowSubmissions(ctx, "", 1, 10)
	if total != 1 || len(left) != 1 || left[0].URL != urls[2] || left[0].Status != indexnow.StatusFailed {
		t.Fatalf("after purge = %+v (total %d), want only the failed row", left, total)
	}
	// A fresh ok row inside the retention window survives.
	if _, err := st.EnqueueIndexNow(ctx, []string{urls[2]}, t0.Add(100*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkIndexNowSuccess(ctx, urls[2], 200, t0.Add(100*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := st.PurgeIndexNowSubmissions(ctx, cutoff); err != nil || n != 0 {
		t.Fatalf("purge at old cutoff removed recent row: %d, %v", n, err)
	}
}
