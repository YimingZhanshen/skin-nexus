package adminapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/jobs"
)

type jobView struct {
	ID          string `json:"id"`
	Plugin      string `json:"plugin"`
	Handler     string `json:"handler"`
	OwnerUID    int64  `json:"ownerUid"`
	State       string `json:"state"`
	Progress    int    `json:"progress"`
	Message     string `json:"message"`
	LastError   string `json:"lastError,omitempty"`
	Attempts    int    `json:"attempts"`
	MaxAttempts int    `json:"maxAttempts"`
	Reclaims    int    `json:"reclaims"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	StartedAt   string `json:"startedAt,omitempty"`
	FinishedAt  string `json:"finishedAt,omitempty"`
	Payload     any    `json:"payload,omitempty"`
	Cursor      any    `json:"cursor,omitempty"`
	Result      any    `json:"result,omitempty"`
}

func jobToView(j jobs.Job) jobView {
	v := jobView{
		ID: j.ID, Plugin: j.Plugin, Handler: j.Handler, OwnerUID: j.OwnerUID,
		State: j.State, Progress: j.Progress, Message: j.Message, LastError: j.LastError,
		Attempts: j.Attempts, MaxAttempts: j.MaxAttempts, Reclaims: j.Reclaims,
		CreatedAt: j.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: j.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if !j.StartedAt.IsZero() {
		v.StartedAt = j.StartedAt.UTC().Format(time.RFC3339)
	}
	if !j.FinishedAt.IsZero() {
		v.FinishedAt = j.FinishedAt.UTC().Format(time.RFC3339)
	}
	if len(j.Payload) > 0 {
		_ = json.Unmarshal(j.Payload, &v.Payload)
	}
	if len(j.Cursor) > 0 {
		_ = json.Unmarshal(j.Cursor, &v.Cursor)
	}
	if len(j.Result) > 0 {
		_ = json.Unmarshal(j.Result, &v.Result)
	}
	return v
}

func (b *Backend) handleJobsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	perPage, _ := strconv.Atoi(q.Get("perPage"))
	list, total, err := b.Jobs.List(r.Context(), strings.TrimSpace(q.Get("plugin")), strings.TrimSpace(q.Get("state")), page, perPage)
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "jobs query failed", i18n.MsgInternal)
		return
	}
	out := make([]jobView, 0, len(list))
	for _, j := range list {
		out = append(out, jobToView(j))
	}
	// as_of lets the panel's batch controls act only on the dead letters the
	// page was showing: rows that fail after this instant are left alone.
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs": out, "total": total, "as_of": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (b *Backend) handleJobGet(w http.ResponseWriter, r *http.Request) {
	j, err := b.Jobs.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErrCode(w, http.StatusNotFound, "job not found", i18n.MsgJobNotFound)
		return
	}
	writeJSON(w, http.StatusOK, jobToView(j))
}

func (b *Backend) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	if err := b.Jobs.RequestCancel(r.Context(), r.PathValue("id")); err != nil {
		writeErrCode(w, http.StatusInternalServerError, "cancel failed", i18n.MsgInternal)
		return
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "plugin_job_cancel", map[string]any{"job": r.PathValue("id")})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *Backend) handleJobResume(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// A queued job whose plugin is not loaded is claimed and requeued on every
	// worker tick (plugin/jobs_worker.go). Refuse the retry instead of parking
	// the job in that loop.
	if j, err := b.Jobs.Get(r.Context(), id); err == nil && jobs.Resumable(j.State) && !b.pluginLoaded(j.Plugin) {
		writeErrCode(w, http.StatusConflict, "the job's plugin is not loaded", i18n.MsgJobRetryUnavailable)
		return
	}
	if err := b.Jobs.Resume(r.Context(), id); err != nil {
		writeErrCode(w, http.StatusConflict, "job cannot be resumed", i18n.MsgJobNotResumable)
		return
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "plugin_job_resume", map[string]any{"job": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *Backend) handleJobDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := b.Jobs.DeleteFailed(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, jobs.ErrNotFound):
			writeErrCode(w, http.StatusNotFound, "job not found", i18n.MsgJobNotFound)
		case errors.Is(err, jobs.ErrNotFailed):
			writeErrCode(w, http.StatusConflict, "only failed jobs can be deleted", i18n.MsgJobNotDeletable)
		default:
			writeErrCode(w, http.StatusInternalServerError, "delete failed", i18n.MsgInternal)
		}
		return
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "plugin_job_delete", map[string]any{"job": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type jobsBeforeBody struct {
	Before string `json:"before"`
}

// parseJobsBefore reads the batch cutoff the panel took from the list
// response's as_of field.
func parseJobsBefore(w http.ResponseWriter, r *http.Request) (time.Time, bool) {
	var body jobsBeforeBody
	if err := jsonDecode(r, &body); err != nil {
		writeErrCode(w, http.StatusBadRequest, "bad request body", i18n.MsgBadBody)
		return time.Time{}, false
	}
	raw := strings.TrimSpace(body.Before)
	if raw == "" {
		writeErrCode(w, http.StatusBadRequest, "before is required", i18n.MsgMissingField)
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "before must be RFC3339", i18n.MsgInvalidValue)
		return time.Time{}, false
	}
	return t.UTC(), true
}

// loadedPluginNames lists the plugins the host currently has loaded. nil means
// the admin surface has no plugin host attached (minimal builds, tests) and
// callers must not filter by plugin.
func (b *Backend) loadedPluginNames() []string {
	if b.plugins == nil || b.plugins.Host == nil {
		return nil
	}
	out := []string{}
	for _, st := range b.plugins.Host.List() {
		if st.State == "loaded" {
			out = append(out, st.Name)
		}
	}
	return out
}

func (b *Backend) pluginLoaded(name string) bool {
	names := b.loadedPluginNames()
	if names == nil {
		return true
	}
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func (b *Backend) handleJobsRetryFailed(w http.ResponseWriter, r *http.Request) {
	before, ok := parseJobsBefore(w, r)
	if !ok {
		return
	}
	n, err := b.Jobs.RetryFailedBefore(r.Context(), before, b.loadedPluginNames())
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "retry failed jobs failed", i18n.MsgInternal)
		return
	}
	if n > 0 {
		b.Store.InsertAudit(r.Context(), actorUID(r), "plugin_job_retry_failed",
			map[string]any{"count": n, "before": before.Format(time.RFC3339Nano)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": n})
}

func (b *Backend) handleJobsDeleteFailed(w http.ResponseWriter, r *http.Request) {
	before, ok := parseJobsBefore(w, r)
	if !ok {
		return
	}
	n, err := b.Jobs.DeleteFailedBefore(r.Context(), before)
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "delete failed jobs failed", i18n.MsgInternal)
		return
	}
	if n > 0 {
		b.Store.InsertAudit(r.Context(), actorUID(r), "plugin_job_delete_failed",
			map[string]any{"count": n, "before": before.Format(time.RFC3339Nano)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": n})
}
