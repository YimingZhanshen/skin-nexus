package webapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/indexnow"
	"skin-nexus/server/internal/siteurl"
)

// fakeIndexNowLedger records what the dispatcher writes without a database:
// these tests prove the event path enqueues before it submits and marks the
// result, not SQL (store tests cover the real ledger).
type fakeIndexNowLedger struct {
	mu       sync.Mutex
	enqueued []string
	ok       []string
	failed   []string
}

func (f *fakeIndexNowLedger) EnqueueIndexNow(_ context.Context, urls []string, _ time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueued = append(f.enqueued, urls...)
	return len(urls), nil
}

func (f *fakeIndexNowLedger) DueIndexNowSubmissions(_ context.Context, _ time.Time, _ int) ([]indexnow.Submission, error) {
	return nil, nil
}

func (f *fakeIndexNowLedger) MarkIndexNowSuccess(_ context.Context, url string, _ int, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ok = append(f.ok, url)
	return nil
}

func (f *fakeIndexNowLedger) MarkIndexNowFailure(_ context.Context, url string, _ int, _ string, _ time.Time, _ bool, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, url)
	return nil
}

func (f *fakeIndexNowLedger) snapshot() (enq, ok, failed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.enqueued...), append([]string(nil), f.ok...), append([]string(nil), f.failed...)
}

// The push must carry exactly the detail-page URLs the sitemap advertises
// (/skinlib/{tid} under the configured site URL) — two URL shapes for one
// page is how index coverage silently drifts.
func TestIndexNowPushBuildsDetailURLs(t *testing.T) {
	siteurl.Set("https://skin.test")
	var mu sync.Mutex
	var got [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URLList []string `json:"urlList"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		mu.Lock()
		got = append(got, payload.URLList)
		mu.Unlock()
	}))
	defer srv.Close()
	led := &fakeIndexNowLedger{}
	client := &indexnow.Client{
		Enabled:  func() bool { return true },
		Key:      "0123456789abcdef",
		Host:     "skin.test",
		Endpoint: srv.URL,
	}
	b := &Backend{IndexNow: indexnow.NewDispatcher(client, led)}
	b.indexNowPush(42, 7)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(got) > 0
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("push batches = %v, want one batch of two", got)
	}
	// The submitted URLs must be the x-default (`?hl=`) canonical variants the
	// sitemap lists; the bare form would be discarded as an alternate.
	if got[0][0] != "https://skin.test/skinlib/42?hl=zh-CN" || got[0][1] != "https://skin.test/skinlib/7?hl=zh-CN" {
		t.Fatalf("urls = %v, want /skinlib/{tid}?hl=zh-CN detail pages", got[0])
	}
	// Ledger first: both URLs were recorded before the request left, and the
	// accepted batch marked both ok. Poll briefly because marks follow the HTTP
	// response on the same goroutine.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := led.snapshot(); len(ok) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	enq, ok, failed := led.snapshot()
	if strings.Join(enq, ",") != strings.Join(got[0], ",") {
		t.Errorf("enqueued = %v, want the submitted URLs %v", enq, got[0])
	}
	if len(ok) != 2 || len(failed) != 0 {
		t.Errorf("ledger marks = %d ok / %d failed, want 2 ok", len(ok), len(failed))
	}
}

// A switch that is off records nothing either: the ledger must not silently
// queue URLs for a site that never opted in.
func TestIndexNowPushOffRecordsNothing(t *testing.T) {
	siteurl.Set("https://skin.test")
	led := &fakeIndexNowLedger{}
	client := &indexnow.Client{
		Enabled:  func() bool { return false },
		Key:      "0123456789abcdef",
		Host:     "skin.test",
		Endpoint: "http://127.0.0.1:1",
	}
	b := &Backend{IndexNow: indexnow.NewDispatcher(client, led)}
	b.indexNowPush(9)
	enq, ok, failed := led.snapshot()
	if len(enq) != 0 || len(ok) != 0 || len(failed) != 0 {
		t.Fatalf("disabled push wrote ledger rows: enq=%v ok=%v failed=%v", enq, ok, failed)
	}
}

// A nil client (feature removed) or empty id list must be a no-op, not a
// panic in a request path.
func TestIndexNowPushNoopWithoutClient(t *testing.T) {
	var b Backend
	b.indexNowPush(1)
	b.indexNowPush()
}

// All three registered events (publish / visibility flip / delete) must route
// through the traced helper — a missing call site is how "off by default"
// turns into "never notifies".
func TestIndexNowWiringCoversAllThreeEvents(t *testing.T) {
	total := 0
	for _, name := range []string{"webapi.go", "skinlib.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		total += strings.Count(string(src), "b.indexNowPush(")
	}
	// upload + patch + delete
	if total != 3 {
		t.Fatalf("indexNowPush call sites = %d, want 3 (upload + visibility + delete)", total)
	}
	// The admin strike and delete remove the same pages from the public
	// library; a missing call site means the crawl signal never fires for
	// operator-driven takedowns.
	admin, err := os.ReadFile("../adminapi/reports.go")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(admin), "b.indexNowPush("); got != 2 {
		t.Fatalf("admin indexNowPush call sites = %d, want 2 (strike + delete)", got)
	}
}
