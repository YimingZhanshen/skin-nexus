package adminapi

// indexnowpush.go: the settings-panel "push current public pages" action.
//
// IndexNow only hears about textures that change, so enabling the feature on a
// site that already has a library notifies nobody until the next upload. This
// route is the operator's one-shot seed (first enable, domain move) and the
// only IndexNow path that reports what actually left the box: event pushes are
// best-effort and silent by design.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/seo"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
)

// indexNowManualBatch is larger than the event path's MaxBatch=10 on purpose:
// the protocol accepts 10,000 URLs per request, and seeding up to 5002 pages in
// chunks of 10 would mean 500 round trips to the engine.
const indexNowManualBatch = 1000

// indexNowAuditTimeout bounds the audit write after the request budget may
// already have been spent by a slow engine.
const indexNowAuditTimeout = 5 * time.Second

// handleIndexNowPush: POST /api/admin/v1/indexnow/push. Body is empty and
// unused; the URL set is derived from the site, never from the request.
func (b *Backend) handleIndexNowPush(w http.ResponseWriter, r *http.Request) {
	uid := actorUID(r)
	if uid == 0 {
		// Same rule as mail-test: a token call has no human to attribute the
		// submission to, and this action has an outward-facing side effect.
		writeErrCode(w, http.StatusForbidden, "sign in with an admin account to push IndexNow", i18n.MsgWebSessionRequired)
		return
	}
	if b.IndexNow == nil || !b.IndexNow.Ready() {
		writeErrCode(w, http.StatusConflict, "IndexNow is off or has no valid key", i18n.MsgIndexNowNotConfigured)
		return
	}
	if !b.indexnowPushMu.TryLock() {
		writeErrCode(w, http.StatusConflict, "an IndexNow push is already running", i18n.MsgIndexNowBusy)
		return
	}
	defer b.indexnowPushMu.Unlock()

	// The panel gives up at 60s; six batches of up to 10s each stay inside it.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rows, err := b.Store.PublicTextureIDs(ctx, store.SitemapIDLimit)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	base := strings.TrimRight(siteurl.Get(), "/")
	urls := make([]string, 0, len(rows)+2)
	// Submit the x-default (`?hl=`) variants, the same URLs the sitemap lists:
	// a bare URL canonicalises to its locale variant, so an engine crawls it,
	// follows the canonical and drops the bare form as an alternate.
	urls = append(urls, seo.XDefaultLocaleURL(base+"/"), seo.XDefaultLocaleURL(base+"/skinlib"))
	for _, row := range rows {
		urls = append(urls, seo.XDefaultLocaleURL(base+"/skinlib/"+strconv.FormatInt(row.TID, 10)))
	}
	accepted, failed, firstStatus := b.IndexNow.PushNow(ctx, urls, indexNowManualBatch)
	if accepted+failed == 0 {
		// The switch was flipped off between Ready() and the first batch:
		// nothing left the box, so answer what is true now instead of a hollow
		// "all accepted". No audit row either — no push happened.
		writeErrCode(w, http.StatusConflict, "IndexNow is off or has no valid key", i18n.MsgIndexNowNotConfigured)
		return
	}
	batches := (len(urls) + indexNowManualBatch - 1) / indexNowManualBatch

	// The request budget may already be gone; the audit row is the durable
	// record of the outward-facing action, so it gets its own context.
	actx, acancel := context.WithTimeout(context.WithoutCancel(r.Context()), indexNowAuditTimeout)
	defer acancel()
	b.Store.InsertAudit(actx, uid, "indexnow_manual_push", map[string]any{
		"urls": len(urls), "batches": batches, "accepted": accepted, "failed": failed,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              failed == 0,
		"urls":            len(urls),
		"batches":         batches,
		"acceptedBatches": accepted,
		"failedBatches":   failed,
		"firstFailStatus": firstStatus,
	})
}
