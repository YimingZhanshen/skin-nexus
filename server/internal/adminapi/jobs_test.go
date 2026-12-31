package adminapi

// jobs_test.go pins the two queue controls that change what runs next. The
// panel's 任务队列 page had no test at all, and the view had drifted from the
// store: Resume accepts a cancelled job (jobs/store.go), while the button was
// offered only for paused/failed — so a cancelled task could be watched but not
// restarted. These tests keep the handler honest about the states it answers
// for, and about leaving an audit row behind for each decision.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/plugin"
)

func jobsBackend(t *testing.T) (*Backend, *jobs.Store) {
	t.Helper()
	m := diagStore(t)
	js := jobs.New(m.DBX())
	b := New(m, nil)
	b.Jobs = js
	b.SettingsDefaults = map[string]string{}
	b.SiteName = "Jobs"
	return b, js
}

func seedJob(t *testing.T, js *jobs.Store, id, state string) {
	t.Helper()
	err := js.Create(context.Background(), jobs.Job{
		ID: id, Plugin: "jobs-fixture", Handler: "tick", OwnerUID: 1, State: state,
		Payload: []byte(`{"steps":12}`), Attempts: 1, MaxAttempts: 3,
		RunAfter: time.Now().UTC().Truncate(time.Millisecond),
	})
	if err != nil {
		t.Fatalf("seed %s job %q: %v", state, id, err)
	}
}

// jobRequest stands in for the mux: the handlers read r.PathValue("id"), which
// only a routed request would carry.
func jobRequest(method, path, id string, uid int64) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.SetPathValue("id", id)
	return r.WithContext(context.WithValue(r.Context(), actorUIDKey{}, uid))
}

func TestJobCancelMovesQueuedToCancelled(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-cancel", "queued")

	w := httptest.NewRecorder()
	b.handleJobCancel(w, jobRequest("POST", "/api/admin/v1/jobs/j-cancel/cancel", "j-cancel", 1))
	if w.Code != http.StatusOK {
		t.Fatalf("cancel queued job = %d %s, want 200", w.Code, w.Body.String())
	}
	got, err := js.Get(context.Background(), "j-cancel")
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	// A job that has not started needs no step boundary: the store settles it
	// straight at 'cancelled', not the intermediate 'cancelling'.
	if got.State != "cancelled" {
		t.Errorf("state after cancel = %q, want cancelled", got.State)
	}
	if total := auditCount(t, b, "plugin_job_cancel"); total != 1 {
		t.Errorf("plugin_job_cancel audit rows = %d, want 1 — cancelling from the panel must be attributable", total)
	}
}

func TestJobResumeAcceptsCancelled(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-resume", "cancelled")

	w := httptest.NewRecorder()
	b.handleJobResume(w, jobRequest("POST", "/api/admin/v1/jobs/j-resume/resume", "j-resume", 1))
	if w.Code != http.StatusOK {
		t.Fatalf("resume cancelled job = %d %s, want 200", w.Code, w.Body.String())
	}
	got, err := js.Get(context.Background(), "j-resume")
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got.State != "queued" {
		t.Errorf("state after resume = %q, want queued", got.State)
	}
	// attempts is reset on resume, so a cancelled-then-resumed job gets its full
	// retry budget back rather than failing on the first stumble.
	if got.Attempts != 0 {
		t.Errorf("attempts after resume = %d, want 0", got.Attempts)
	}
	if total := auditCount(t, b, "plugin_job_resume"); total != 1 {
		t.Errorf("plugin_job_resume audit rows = %d, want 1", total)
	}
}

func TestJobResumeRejectsFinishedJob(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-done", "done")

	w := httptest.NewRecorder()
	b.handleJobResume(w, jobRequest("POST", "/api/admin/v1/jobs/j-done/resume", "j-done", 1))
	if w.Code != http.StatusConflict {
		t.Fatalf("resume a finished job = %d %s, want 409", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "job.not_resumable") {
		t.Errorf("body %s should carry the code the dictionary translates", w.Body.String())
	}
	if total := auditCount(t, b, "plugin_job_resume"); total != 0 {
		t.Errorf("a refused resume wrote %d audit rows, want 0", total)
	}
}

func TestJobsListFiltersByPluginAndState(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-a", "queued")
	if err := js.Create(context.Background(), jobs.Job{
		ID: "j-b", Plugin: "other-plugin", Handler: "tick", OwnerUID: 1, State: "failed",
		Payload: []byte(`{}`), MaxAttempts: 3, RunAfter: time.Now().UTC().Truncate(time.Millisecond),
	}); err != nil {
		t.Fatalf("seed second job: %v", err)
	}

	w := httptest.NewRecorder()
	b.handleJobsList(w, httptest.NewRequest("GET", "/api/admin/v1/jobs?plugin=jobs-fixture&state=queued", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Jobs  []jobView `json:"jobs"`
		Total int       `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, w.Body.String())
	}
	if out.Total != 1 || len(out.Jobs) != 1 || out.Jobs[0].ID != "j-a" {
		t.Errorf("filtered list = total %d ids %v, want only j-a", out.Total, jobIDs(out.Jobs))
	}
	if out.Jobs[0].Payload == nil {
		t.Errorf("job %q lost its payload in the view — the panel reads it to explain what the job was asked to do", out.Jobs[0].ID)
	}
}

func jobIDs(list []jobView) []string {
	out := make([]string, 0, len(list))
	for _, j := range list {
		out = append(out, j.ID)
	}
	return out
}

func auditCount(t *testing.T, b *Backend, action string) int {
	t.Helper()
	_, total, err := b.Store.AdminAudit(context.Background(), "", action, 1, 10)
	if err != nil {
		t.Fatalf("read audit rows for %q: %v", action, err)
	}
	return total
}

func seedFailedJobAt(t *testing.T, js *jobs.Store, id, pluginName string, updated time.Time) {
	t.Helper()
	err := js.Create(context.Background(), jobs.Job{
		ID: id, Plugin: pluginName, Handler: "tick", OwnerUID: 1, State: "failed",
		Payload: []byte(`{"steps":12}`), Attempts: 6, MaxAttempts: 3, LastError: "boom", Message: "stalled",
		RunAfter: updated, CreatedAt: updated, UpdatedAt: updated,
	})
	if err != nil {
		t.Fatalf("seed failed job %q: %v", id, err)
	}
}

func TestJobDeleteOnlyRemovesFailedRows(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-dead", "failed")
	seedJob(t, js, "j-live", "queued")

	w := httptest.NewRecorder()
	b.handleJobDelete(w, jobRequest("DELETE", "/api/admin/v1/jobs/j-dead", "j-dead", 1))
	if w.Code != http.StatusOK {
		t.Fatalf("delete failed job = %d %s, want 200", w.Code, w.Body.String())
	}
	if _, err := js.Get(context.Background(), "j-dead"); err == nil {
		t.Fatal("deleted dead letter is still in the store")
	}
	if got := auditCount(t, b, "plugin_job_delete"); got != 1 {
		t.Errorf("plugin_job_delete audit rows = %d, want 1", got)
	}

	w = httptest.NewRecorder()
	b.handleJobDelete(w, jobRequest("DELETE", "/api/admin/v1/jobs/j-live", "j-live", 1))
	if w.Code != http.StatusConflict {
		t.Fatalf("delete queued job = %d %s, want 409", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "job.not_deletable") {
		t.Errorf("body %s should carry job.not_deletable", w.Body.String())
	}
	if _, err := js.Get(context.Background(), "j-live"); err != nil {
		t.Errorf("queued job disappeared after refused delete: %v", err)
	}

	w = httptest.NewRecorder()
	b.handleJobDelete(w, jobRequest("DELETE", "/api/admin/v1/jobs/j-missing", "j-missing", 1))
	if w.Code != http.StatusNotFound {
		t.Fatalf("delete missing job = %d %s, want 404", w.Code, w.Body.String())
	}
	if got := auditCount(t, b, "plugin_job_delete"); got != 1 {
		t.Errorf("refused deletes changed the audit count to %d, want 1", got)
	}
}

func TestJobsListCarriesAsOf(t *testing.T) {
	b, js := jobsBackend(t)
	seedJob(t, js, "j-a", "failed")
	w := httptest.NewRecorder()
	b.handleJobsList(w, httptest.NewRequest("GET", "/api/admin/v1/jobs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	var out struct {
		AsOf string `json:"as_of"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, out.AsOf); err != nil {
		t.Errorf("as_of = %q is not RFC3339: %v", out.AsOf, err)
	}
}

func batchJobRequest(path, body string, uid int64) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r.WithContext(context.WithValue(r.Context(), actorUIDKey{}, uid))
}

func TestJobsRetryFailedBatchRespectsCutoff(t *testing.T) {
	b, js := jobsBackend(t)
	now := time.Now().UTC()
	seedFailedJobAt(t, js, "j-old", "jobs-fixture", now.Add(-10*time.Minute))
	seedFailedJobAt(t, js, "j-new", "jobs-fixture", now.Add(-time.Second))
	seedJob(t, js, "j-queued", "queued")

	cutoff := now.Add(-time.Minute).Format(time.RFC3339)
	w := httptest.NewRecorder()
	b.handleJobsRetryFailed(w, batchJobRequest("/api/admin/v1/jobs/retry-failed", `{"before":"`+cutoff+`"}`, 1))
	if w.Code != http.StatusOK {
		t.Fatalf("retry-failed = %d %s, want 200", w.Code, w.Body.String())
	}
	var out struct {
		Affected int `json:"affected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Affected != 1 {
		t.Fatalf("reply = %s (err %v), want affected 1", w.Body.String(), err)
	}
	old, err := js.Get(context.Background(), "j-old")
	if err != nil {
		t.Fatal(err)
	}
	if old.State != "queued" || old.Attempts != 0 || old.LastError != "" || old.Message != "" {
		t.Errorf("old dead letter after retry = %+v", old)
	}
	if got, _ := js.Get(context.Background(), "j-new"); got.State != "failed" {
		t.Errorf("dead letter failed after the cutoff was retried: state=%q", got.State)
	}
	if got, _ := js.Get(context.Background(), "j-queued"); got.State != "queued" || got.Attempts != 1 {
		t.Errorf("queued job was touched: %+v", got)
	}
	if got := auditCount(t, b, "plugin_job_retry_failed"); got != 1 {
		t.Errorf("plugin_job_retry_failed audit rows = %d, want 1", got)
	}

	// A second run with nothing left to retry writes no audit row.
	w = httptest.NewRecorder()
	b.handleJobsRetryFailed(w, batchJobRequest("/api/admin/v1/jobs/retry-failed", `{"before":"`+cutoff+`"}`, 1))
	if w.Code != http.StatusOK {
		t.Fatalf("empty retry-failed = %d %s", w.Code, w.Body.String())
	}
	if got := auditCount(t, b, "plugin_job_retry_failed"); got != 1 {
		t.Errorf("no-op batch retry wrote an audit row (count %d)", got)
	}
}

func TestJobsDeleteFailedBatchRespectsCutoff(t *testing.T) {
	b, js := jobsBackend(t)
	now := time.Now().UTC()
	seedFailedJobAt(t, js, "j-old", "jobs-fixture", now.Add(-10*time.Minute))
	seedFailedJobAt(t, js, "j-new", "jobs-fixture", now.Add(-time.Second))
	seedJob(t, js, "j-queued", "queued")

	cutoff := now.Add(-time.Minute).Format(time.RFC3339)
	w := httptest.NewRecorder()
	b.handleJobsDeleteFailed(w, batchJobRequest("/api/admin/v1/jobs/delete-failed", `{"before":"`+cutoff+`"}`, 1))
	if w.Code != http.StatusOK {
		t.Fatalf("delete-failed = %d %s, want 200", w.Code, w.Body.String())
	}
	var out struct {
		Affected int `json:"affected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Affected != 1 {
		t.Fatalf("reply = %s (err %v), want affected 1", w.Body.String(), err)
	}
	if _, err := js.Get(context.Background(), "j-old"); err == nil {
		t.Error("old dead letter survived delete-failed")
	}
	for _, id := range []string{"j-new", "j-queued"} {
		if _, err := js.Get(context.Background(), id); err != nil {
			t.Errorf("%s was removed by delete-failed: %v", id, err)
		}
	}
	if got := auditCount(t, b, "plugin_job_delete_failed"); got != 1 {
		t.Errorf("plugin_job_delete_failed audit rows = %d, want 1", got)
	}
}

func TestJobsBatchRejectsBadCutoff(t *testing.T) {
	b, _ := jobsBackend(t)
	cases := []struct {
		body string
		code string
	}{
		{``, "common.bad_body"},
		{`{`, "common.bad_body"},
		{`{}`, "common.missing_field"},
		{`{"before":"  "}`, "common.missing_field"},
		{`{"before":"yesterday"}`, "common.invalid_value"},
	}
	for _, c := range cases {
		for _, h := range []struct {
			name string
			fn   func(http.ResponseWriter, *http.Request)
		}{
			{"retry", b.handleJobsRetryFailed},
			{"delete", b.handleJobsDeleteFailed},
		} {
			w := httptest.NewRecorder()
			h.fn(w, batchJobRequest("/x", c.body, 1))
			if w.Code != http.StatusBadRequest {
				t.Errorf("%s %q = %d %s, want 400", h.name, c.body, w.Code, w.Body.String())
				continue
			}
			if !strings.Contains(w.Body.String(), c.code) {
				t.Errorf("%s %q code: body %s should carry %s", h.name, c.body, w.Body.String(), c.code)
			}
		}
	}
}

func jobsBackendWithPlugin(t *testing.T, loaded string) (*Backend, *jobs.Store) {
	t.Helper()
	m := diagStore(t)
	js := jobs.New(m.DBX())
	b := New(m, nil)
	b.Jobs = js
	b.SettingsDefaults = map[string]string{}
	root := t.TempDir()
	dir := filepath.Join(root, loaded)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + loaded + `","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["textures:read"]}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`skin.log("ready");`), 0o644); err != nil {
		t.Fatal(err)
	}
	host := plugin.NewHost(plugin.RuntimeConfig{Dir: root, HostVersion: "0.8.0", State: m})
	t.Cleanup(func() { _ = host.Close() })
	if err := host.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := host.Enable(context.Background(), loaded); err != nil {
		t.Fatalf("enable test plugin %s: %v", loaded, err)
	}
	b.MountPlugins(PluginsDeps{Host: host})
	return b, js
}

func TestJobResumeChecksPluginLoaded(t *testing.T) {
	b, js := jobsBackendWithPlugin(t, "demo")
	seedFailedJobAt(t, js, "j-ghost", "gone", time.Now().UTC())
	seedFailedJobAt(t, js, "j-demo", "demo", time.Now().UTC())

	w := httptest.NewRecorder()
	b.handleJobResume(w, jobRequest("POST", "/api/admin/v1/jobs/j-ghost/resume", "j-ghost", 1))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "job.retry_unavailable") {
		t.Fatalf("resume job of unloaded plugin = %d %s, want 409 job.retry_unavailable", w.Code, w.Body.String())
	}
	if got, _ := js.Get(context.Background(), "j-ghost"); got.State != "failed" {
		t.Errorf("refused retry changed state to %q", got.State)
	}

	w = httptest.NewRecorder()
	b.handleJobResume(w, jobRequest("POST", "/api/admin/v1/jobs/j-demo/resume", "j-demo", 1))
	if w.Code != http.StatusOK {
		t.Fatalf("resume job of loaded plugin = %d %s, want 200", w.Code, w.Body.String())
	}
	if got, _ := js.Get(context.Background(), "j-demo"); got.State != "queued" {
		t.Errorf("state after retry = %q, want queued", got.State)
	}
}

func TestJobsRetryFailedSkipsUnloadedPlugins(t *testing.T) {
	b, js := jobsBackendWithPlugin(t, "demo")
	old := time.Now().UTC().Add(-10 * time.Minute)
	seedFailedJobAt(t, js, "j-demo", "demo", old)
	seedFailedJobAt(t, js, "j-ghost", "gone", old)

	w := httptest.NewRecorder()
	b.handleJobsRetryFailed(w, batchJobRequest("/api/admin/v1/jobs/retry-failed",
		`{"before":"`+time.Now().UTC().Format(time.RFC3339)+`"}`, 1))
	if w.Code != http.StatusOK {
		t.Fatalf("retry-failed = %d %s", w.Code, w.Body.String())
	}
	if got, _ := js.Get(context.Background(), "j-demo"); got.State != "queued" {
		t.Errorf("loaded plugin's dead letter state = %q, want queued", got.State)
	}
	if got, _ := js.Get(context.Background(), "j-ghost"); got.State != "failed" {
		t.Errorf("unloaded plugin's dead letter was retried: state=%q", got.State)
	}
}
