package adminapi

// indexnowledger.go: read and requeue views over the IndexNow submit ledger.
// The dispatcher records every announced URL first; these endpoints let the
// operator see the counts and recent rows and send failed rows back through
// the retry sweep without waiting for the automatic backoff.

import (
	"net/http"
	"strconv"
	"time"

	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/indexnow"
)

// GET /api/admin/v1/indexnow/submissions?status=&page=&pageSize=
func (b *Backend) handleIndexNowSubmissions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	switch status {
	case "", indexnow.StatusPending, indexnow.StatusOK, indexnow.StatusFailed:
	default:
		writeErrCode(w, http.StatusBadRequest, "unknown submission status filter", i18n.MsgInvalidValue)
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if size < 1 || size > 100 {
		size = 20
	}
	rows, total, err := b.Store.ListIndexNowSubmissions(r.Context(), status, page, size)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	counts, err := b.Store.CountIndexNowSubmissions(r.Context())
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"submissions": rows, "total": total, "page": page, "pageSize": size, "counts": counts,
	})
}

// POST /api/admin/v1/indexnow/retry-failed — requeues every failed row
// (including terminal ones) as pending with a fresh attempt budget and kicks
// one sweep. Web session only: requeueing sends URLs to the engine, so the
// audit row needs a human actor just like the manual push.
func (b *Backend) handleIndexNowRetryFailed(w http.ResponseWriter, r *http.Request) {
	uid := actorUID(r)
	if uid == 0 {
		writeErrCode(w, http.StatusForbidden, "sign in with an admin account to retry IndexNow submissions", i18n.MsgWebSessionRequired)
		return
	}
	if b.IndexNow == nil || !b.IndexNow.Ready() {
		writeErrCode(w, http.StatusConflict, "IndexNow is off or has no valid key", i18n.MsgIndexNowNotConfigured)
		return
	}
	n, err := b.Store.RetryFailedIndexNow(r.Context(), time.Now().UTC())
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	if n > 0 {
		b.Store.InsertAudit(r.Context(), uid, "indexnow_retry_failed", map[string]any{"requeued": n})
		b.IndexNow.Kick()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requeued": n})
}
