package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/indexnow"
)

type indexNowSubmissionsBody struct {
	Submissions []struct {
		ID             int64      `json:"id"`
		URL            string     `json:"url"`
		Status         string     `json:"status"`
		Attempts       int        `json:"attempts"`
		LastHTTPStatus int        `json:"lastHttpStatus"`
		LastError      string     `json:"lastError"`
		NextAttemptAt  *time.Time `json:"nextAttemptAt"`
	} `json:"submissions"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
	Counts   struct {
		OK      int `json:"ok"`
		Pending int `json:"pending"`
		Failed  int `json:"failed"`
	} `json:"counts"`
}

// A manual push goes through the ledger: accepted URLs are marked ok, rejected
// batches leave failed rows with a retry deadline for the sweep.
func TestIndexNowManualPushRecordsLedger(t *testing.T) {
	b, uid := indexNowPushBackend(t)
	seedIndexNowTextures(t, b, uid, 1001)
	sink := &indexNowSink{codes: []int{200, 500}}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	b.IndexNow = indexnow.NewDispatcher(indexNowPushClient(srv.URL), b.Store)

	rec := httptest.NewRecorder()
	b.handleIndexNowPush(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s, want 200", rec.Code, rec.Body.String())
	}
	counts, err := b.Store.CountIndexNowSubmissions(context.Background())
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if counts.OK != 1000 || counts.Failed != 3 || counts.Pending != 0 {
		t.Fatalf("counts = %+v, want 1000 ok / 3 failed / 0 pending", counts)
	}
	failed, total, err := b.Store.ListIndexNowSubmissions(context.Background(), indexnow.StatusFailed, 1, 10)
	if err != nil || total != 3 || len(failed) != 3 {
		t.Fatalf("failed list = %d rows (total %d, err %v), want 3", len(failed), total, err)
	}
	for _, row := range failed {
		if row.Attempts != 1 || row.LastHTTPStatus != 500 || row.LastError != "HTTP 500" || row.NextAttemptAt == nil {
			t.Errorf("failed row = %+v, want attempts 1, HTTP 500, retry scheduled", row)
		}
	}
	okRows, okTotal, err := b.Store.ListIndexNowSubmissions(context.Background(), indexnow.StatusOK, 1, 10)
	if err != nil || okTotal != 1000 || len(okRows) != 10 {
		t.Fatalf("ok list = %d rows (total %d, err %v), want page of 10 out of 1000", len(okRows), okTotal, err)
	}
	if okRows[0].Status != indexnow.StatusOK || okRows[0].LastHTTPStatus != 200 || okRows[0].NextAttemptAt != nil {
		t.Errorf("ok row = %+v, want ok/200/no next attempt", okRows[0])
	}
}

// The ledger endpoint paginates, filters by status and answers counts; an
// unknown status is a validation error, not an empty list.
func TestAdminIndexNowSubmissionsListAndFilter(t *testing.T) {
	b, _ := indexNowPushBackend(t)
	ctx := context.Background()
	now := time.Now().UTC()
	urls := []string{
		"https://skin.test/skinlib/1?hl=zh-CN",
		"https://skin.test/skinlib/2?hl=zh-CN",
		"https://skin.test/skinlib/3?hl=zh-CN",
	}
	if _, err := b.Store.EnqueueIndexNow(ctx, urls, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.MarkIndexNowSuccess(ctx, urls[0], 200, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.MarkIndexNowFailure(ctx, urls[1], 500, "HTTP 500", now.Add(time.Minute), false, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.MarkIndexNowFailure(ctx, urls[2], 429, "HTTP 429", time.Time{}, true, now); err != nil {
		t.Fatal(err)
	}

	get := func(q string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/admin/v1/indexnow/submissions"+q, nil)
		rec := httptest.NewRecorder()
		b.handleIndexNowSubmissions(rec, r)
		return rec
	}
	rec := get("?status=failed&page=1&pageSize=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var body indexNowSubmissionsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body.Total != 2 || body.Page != 1 || body.PageSize != 1 || len(body.Submissions) != 1 {
		t.Fatalf("body = %+v, want one failed row of two", body)
	}
	if body.Counts.OK != 1 || body.Counts.Failed != 2 || body.Counts.Pending != 0 {
		t.Fatalf("counts = %+v, want 1 ok / 0 pending / 2 failed", body.Counts)
	}
	if body.Submissions[0].Status != indexnow.StatusFailed || body.Submissions[0].Attempts != 1 {
		t.Errorf("row = %+v, want first failed row (attempts 1)", body.Submissions[0])
	}

	all := get("?pageSize=50")
	var allBody indexNowSubmissionsBody
	if err := json.Unmarshal(all.Body.Bytes(), &allBody); err != nil {
		t.Fatal(err)
	}
	if allBody.Total != 3 || len(allBody.Submissions) != 3 {
		t.Fatalf("all = %d rows of %d, want 3", len(allBody.Submissions), allBody.Total)
	}

	bad := get("?status=weird")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d %s, want 400", bad.Code, bad.Body.String())
	}
	if code := bodyCode(t, bad); code != "common.invalid_value" {
		t.Fatalf("code = %q, want common.invalid_value", code)
	}
}

// Retry-failed is a human action with outward consequences: a machine token is
// refused, a disabled client answers 409, and a web admin requeues every
// failed row (terminal included), audits the action, and kicks a sweep.
func TestAdminIndexNowRetryFailed(t *testing.T) {
	b, uid := indexNowPushBackend(t)
	ctx := context.Background()
	now := time.Now().UTC()
	urls := []string{
		"https://skin.test/skinlib/10?hl=zh-CN",
		"https://skin.test/skinlib/11?hl=zh-CN",
		"https://skin.test/skinlib/12?hl=zh-CN",
	}
	if _, err := b.Store.EnqueueIndexNow(ctx, urls, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Store.MarkIndexNowSuccess(ctx, urls[0], 200, now); err != nil {
		t.Fatal(err)
	}
	// One retryable failure and one terminal row (attempts already at the cap).
	if err := b.Store.MarkIndexNowFailure(ctx, urls[1], 500, "HTTP 500", now.Add(time.Minute), false, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < indexnow.MaxAttempts; i++ {
		terminal := i == indexnow.MaxAttempts-1
		var next time.Time
		if !terminal {
			next = now.Add(indexnow.RetryDelay(i + 1))
		}
		if err := b.Store.MarkIndexNowFailure(ctx, urls[2], 503, "HTTP 503", next, terminal, now); err != nil {
			t.Fatal(err)
		}
	}

	// Machine token: no human actor to attribute the outward action to.
	b.AdminTok = "machine-token"
	mr := httptest.NewRequest(http.MethodPost, "/api/admin/v1/indexnow/retry-failed", nil)
	mr.Header.Set("X-Admin-Token", "machine-token")
	mrec := httptest.NewRecorder()
	b.Handler().ServeHTTP(mrec, mr)
	if mrec.Code != http.StatusForbidden {
		t.Fatalf("machine token retry = %d %s, want 403", mrec.Code, mrec.Body.String())
	}
	if code := bodyCode(t, mrec); code != "admin.web_session_required" {
		t.Fatalf("code = %q, want admin.web_session_required", code)
	}

	// Feature off: 409, ledger untouched.
	rec := httptest.NewRecorder()
	b.handleIndexNowRetryFailed(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusConflict || bodyCode(t, rec) != "indexnow.not_configured" {
		t.Fatalf("disabled retry = %d %s, want 409 indexnow.not_configured", rec.Code, rec.Body.String())
	}
	if c, _ := b.Store.CountIndexNowSubmissions(ctx); c.Failed != 2 {
		t.Fatalf("disabled retry changed the ledger: %+v", c)
	}

	// Enabled: both failed rows requeue, the sweep submits them, audit records it.
	sink := &indexNowSink{}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	b.IndexNow = indexnow.NewDispatcher(indexNowPushClient(srv.URL), b.Store)
	rec = httptest.NewRecorder()
	b.handleIndexNowRetryFailed(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var body struct {
		OK       bool  `json:"ok"`
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if !body.OK || body.Requeued != 2 {
		t.Fatalf("body = %+v, want ok requeued 2", body)
	}
	entries, _, err := b.Store.AdminAudit(ctx, "", "indexnow_retry_failed", 1, 10)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0]["detail"].(string), `"requeued":2`) {
		t.Fatalf("audit entries = %v, want one row with requeued 2", entries)
	}
	// The kicked sweep retries the two requeued rows against the fake engine.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := b.Store.CountIndexNowSubmissions(ctx); err == nil && c.OK == 3 && c.Failed == 0 && c.Pending == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c, err := b.Store.CountIndexNowSubmissions(ctx); err != nil || c.OK != 3 || c.Failed != 0 || c.Pending != 0 {
		t.Fatalf("after retry counts = %+v err=%v, want 3 ok", c, err)
	}
	if reqs := sink.requests(); len(reqs) != 1 || len(reqs[0]) != 2 {
		t.Fatalf("engine requests = %v, want one batch of the two requeued URLs", reqs)
	}

	// Nothing failed left: a second click is a truthful zero, with no new audit.
	rec = httptest.NewRecorder()
	b.handleIndexNowRetryFailed(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusOK {
		t.Fatalf("second retry = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Requeued != 0 {
		t.Fatalf("second retry requeued %d, want 0", body.Requeued)
	}
	if entries, _, _ := b.Store.AdminAudit(ctx, "", "indexnow_retry_failed", 1, 10); len(entries) != 1 {
		t.Fatalf("zero requeue must not add an audit row: %v", entries)
	}
}
