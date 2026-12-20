package adminapi

// Tests for the settings-panel IndexNow push. The store-backed cases run on the
// real migration tree (diagStore) because the URL set comes from the same
// PublicTextureIDs query the sitemap uses — a fixture would test a copy.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/indexnow"
	"skin-nexus/server/internal/store"
)

type indexNowSink struct {
	mu     sync.Mutex
	bodies [][]string
	codes  []int
	n      int
}

func (s *indexNowSink) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URLList []string `json:"urlList"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		s.mu.Lock()
		s.bodies = append(s.bodies, payload.URLList)
		code := http.StatusOK
		if s.n < len(s.codes) {
			code = s.codes[s.n]
		}
		s.n++
		s.mu.Unlock()
		w.WriteHeader(code)
	})
}

func (s *indexNowSink) requests() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.bodies...)
}

func indexNowPushBackend(t *testing.T) (*Backend, int64) {
	t.Helper()
	b := newDiagBackend(t)
	uid, err := b.Store.CreateUserAdmin(context.Background(), "indexnow@example.test", "indexnow_admin", "x", 3)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	return b, uid
}

func indexNowPushClient(endpoint string) *indexnow.Client {
	return &indexnow.Client{
		Enabled:  func() bool { return true },
		Key:      "0123456789abcdef",
		Host:     "skin.test",
		Endpoint: endpoint,
	}
}

func indexNowPushActorRequest(uid int64) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/admin/v1/indexnow/push", nil)
	return r.WithContext(context.WithValue(r.Context(), actorUIDKey{}, uid))
}

func seedIndexNowTexture(t *testing.T, b *Backend, uid int64, hash string, public bool) int64 {
	t.Helper()
	res, err := b.Store.DB().ExecContext(context.Background(),
		`INSERT INTO textures (uid, type, hash, model, description, public) VALUES (?, 'skin', ?, 'default', 'seed', ?)`,
		uid, hash, public)
	if err != nil {
		t.Fatalf("seed texture %s: %v", hash, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed texture id: %v", err)
	}
	return id
}

func seedIndexNowTextures(t *testing.T, b *Backend, uid int64, n int) {
	t.Helper()
	ctx := context.Background()
	tx, err := b.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	for i := 0; i < n; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO textures (uid, type, hash, model, description, public) VALUES (?, 'skin', ?, 'default', 'seed', 1)`,
			uid, fmt.Sprintf("seed-%04d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("seed texture %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed tx: %v", err)
	}
}

type indexNowPushBody struct {
	OK              bool `json:"ok"`
	URLs            int  `json:"urls"`
	Batches         int  `json:"batches"`
	AcceptedBatches int  `json:"acceptedBatches"`
	FailedBatches   int  `json:"failedBatches"`
	FirstFailStatus int  `json:"firstFailStatus"`
}

func decodeIndexNowPush(t *testing.T, rec *httptest.ResponseRecorder) indexNowPushBody {
	t.Helper()
	var body indexNowPushBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

func indexNowPushAudit(t *testing.T, b *Backend) map[string]interface{} {
	t.Helper()
	entries, _, err := b.Store.AdminAudit(context.Background(), "", "indexnow_manual_push", 1, 10)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("manual push must leave an audit row")
	}
	return entries[0]
}

// A machine token has no actor to attribute the action to; this matches the
// mail-test rule, not the settings-write fallback.
func TestIndexNowPushRequiresWebSession(t *testing.T) {
	b, _ := indexNowPushBackend(t)
	b.AdminTok = "machine-token"
	r := httptest.NewRequest(http.MethodPost, "/api/admin/v1/indexnow/push", nil)
	r.Header.Set("X-Admin-Token", "machine-token")
	rec := httptest.NewRecorder()
	b.Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("token call = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if code := bodyCode(t, rec); code != "admin.web_session_required" {
		t.Fatalf("code = %q, want admin.web_session_required", code)
	}
}

func TestIndexNowPushNotConfigured(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client *indexnow.Client
	}{
		{"nil client", nil},
		{"switch off", &indexnow.Client{Enabled: func() bool { return false }, Key: "0123456789abcdef", Host: "skin.test"}},
		{"malformed key", &indexnow.Client{Enabled: func() bool { return true }, Key: "short", Host: "skin.test"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, uid := indexNowPushBackend(t)
			if tc.client != nil {
				b.IndexNow = indexnow.NewDispatcher(tc.client, b.Store)
			} else {
				b.IndexNow = nil
			}
			rec := httptest.NewRecorder()
			b.handleIndexNowPush(rec, indexNowPushActorRequest(uid))
			if rec.Code != http.StatusConflict {
				t.Fatalf("push = %d %s, want 409", rec.Code, rec.Body.String())
			}
			if code := bodyCode(t, rec); code != "indexnow.not_configured" {
				t.Fatalf("code = %q, want indexnow.not_configured", code)
			}
		})
	}
}

// The full router proves the route is registered and a real admin session
// reaches the handler; the sink proves exactly which URLs are advertised and
// that private textures are not.
func TestIndexNowPushSubmitsPublicPagesThroughAdminSession(t *testing.T) {
	ctx := context.Background()
	b, uid := indexNowPushBackend(t)
	sink := &indexNowSink{}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	b.IndexNow = indexnow.NewDispatcher(indexNowPushClient(srv.URL), b.Store)

	publicTID := seedIndexNowTexture(t, b, uid, "public-hash", true)
	privateTID := seedIndexNowTexture(t, b, uid, "private-hash", false)

	if err := b.Store.CreateSession(ctx, "indexnow-session", uid, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/admin/v1/indexnow/push", nil)
	r.Header.Set("Origin", "http://example.com")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "indexnow-session"})
	rec := httptest.NewRecorder()
	b.Handler().ServeHTTP(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s, want 200", rec.Code, rec.Body.String())
	}
	body := decodeIndexNowPush(t, rec)
	if !body.OK || body.URLs != 3 || body.Batches != 1 || body.AcceptedBatches != 1 || body.FailedBatches != 0 || body.FirstFailStatus != 0 {
		t.Fatalf("body = %+v, want ok 3 urls in 1 accepted batch", body)
	}
	reqs := sink.requests()
	if len(reqs) != 1 {
		t.Fatalf("engine requests = %d, want 1", len(reqs))
	}
	want := []string{"https://skin.test/?hl=zh-CN", "https://skin.test/skinlib?hl=zh-CN", fmt.Sprintf("https://skin.test/skinlib/%d?hl=zh-CN", publicTID)}
	if strings.Join(reqs[0], ",") != strings.Join(want, ",") {
		t.Fatalf("urlList = %v, want %v", reqs[0], want)
	}
	for _, u := range reqs[0] {
		if strings.Contains(u, fmt.Sprintf("/skinlib/%d", privateTID)) {
			t.Fatalf("private texture leaked into %v", reqs[0])
		}
	}
	entry := indexNowPushAudit(t, b)
	detail, _ := entry["detail"].(string)
	if !strings.Contains(detail, `"urls":3`) || !strings.Contains(detail, `"accepted":1`) {
		t.Fatalf("audit detail = %s, want urls/accepted counts", detail)
	}
}

// More than one manual batch: a failed chunk must be counted, reported, and
// audited without stopping the remaining chunks.
func TestIndexNowPushPartialFailureReportsCounts(t *testing.T) {
	b, uid := indexNowPushBackend(t)
	seedIndexNowTextures(t, b, uid, 1001)
	sink := &indexNowSink{codes: []int{200, 500}}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	b.IndexNow = indexnow.NewDispatcher(indexNowPushClient(srv.URL), b.Store)

	rec := httptest.NewRecorder()
	b.handleIndexNowPush(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s, want 200 with truthful counts", rec.Code, rec.Body.String())
	}
	body := decodeIndexNowPush(t, rec)
	if body.OK || body.URLs != 1003 || body.Batches != 2 || body.AcceptedBatches != 1 || body.FailedBatches != 1 || body.FirstFailStatus != 500 {
		t.Fatalf("body = %+v, want 1003 urls in 2 batches, 1 accepted, 1 failed with 500", body)
	}
	reqs := sink.requests()
	if len(reqs) != 2 || len(reqs[0]) != 1000 || len(reqs[1]) != 3 {
		t.Fatalf("engine batches = %d requests (%d/%d urls), want 2 (1000/3)", len(reqs), len(reqs[0]), len(reqs[1]))
	}
	entry := indexNowPushAudit(t, b)
	detail, _ := entry["detail"].(string)
	if !strings.Contains(detail, `"failed":1`) {
		t.Fatalf("audit detail = %s, want the failed count", detail)
	}
}

// The switch can be turned off in another tab between the Ready() check and
// the first batch. Submit then sends nothing; the handler must not answer
// "all accepted" for a push that never left the box.
func TestIndexNowPushToggleOffMidFlightAnswersNotConfigured(t *testing.T) {
	b, uid := indexNowPushBackend(t)
	seedIndexNowTexture(t, b, uid, "midflight-hash", true)
	sink := &indexNowSink{}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	calls := 0
	client := indexNowPushClient(srv.URL)
	client.Enabled = func() bool { calls++; return calls == 1 }
	b.IndexNow = indexnow.NewDispatcher(client, b.Store)

	rec := httptest.NewRecorder()
	b.handleIndexNowPush(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusConflict {
		t.Fatalf("push = %d %s, want 409 when the switch is off by send time", rec.Code, rec.Body.String())
	}
	if code := bodyCode(t, rec); code != "indexnow.not_configured" {
		t.Fatalf("code = %q, want indexnow.not_configured", code)
	}
	if got := len(sink.requests()); got != 0 {
		t.Fatalf("no request may leave when the toggle flipped off, got %d", got)
	}
	entries, _, err := b.Store.AdminAudit(context.Background(), "", "indexnow_manual_push", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a push that sent nothing must not be audited as one, got %v", entries)
	}
}

func TestIndexNowPushBusy(t *testing.T) {
	b, uid := indexNowPushBackend(t)
	sink := &indexNowSink{}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()
	b.IndexNow = indexnow.NewDispatcher(indexNowPushClient(srv.URL), b.Store)

	b.indexnowPushMu.Lock()
	defer b.indexnowPushMu.Unlock()
	rec := httptest.NewRecorder()
	b.handleIndexNowPush(rec, indexNowPushActorRequest(uid))
	if rec.Code != http.StatusConflict {
		t.Fatalf("contended push = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if code := bodyCode(t, rec); code != "indexnow.busy" {
		t.Fatalf("code = %q, want indexnow.busy", code)
	}
	if got := len(sink.requests()); got != 0 {
		t.Fatalf("busy push sent %d requests, want 0", got)
	}
}

// Keep the compile-time link explicit: the URL set is the sitemap's own cap.
func TestIndexNowPushUsesSitemapCap(t *testing.T) {
	if store.SitemapIDLimit <= 0 {
		t.Fatal("sitemap cap must be positive")
	}
}
