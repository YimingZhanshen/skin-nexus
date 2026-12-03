package indexnow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

type capture struct {
	mu   sync.Mutex
	body [][]string
}

func (c *capture) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Host    string   `json:"host"`
			Key     string   `json:"key"`
			URLList []string `json:"urlList"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		c.mu.Lock()
		c.body = append(c.body, payload.URLList)
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
}

func (c *capture) urls() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]string(nil), c.body...)
}

func activeClient(endpoint string) *Client {
	return &Client{
		Enabled:  func() bool { return true },
		Key:      "0123456789abcdef",
		Host:     "skins.example.com",
		Endpoint: endpoint,
	}
}

// With the feature off, nothing may leave the box — this is the promise that
// makes the default safe to ship.
func TestDisabledPushesNothing(t *testing.T) {
	var cap capture
	srv := httptest.NewServer(cap.handler())
	defer srv.Close()
	c := activeClient(srv.URL)
	c.Enabled = func() bool { return false }
	c.Push(context.Background(), []string{"https://skins.example.com/skinlib/1"})
	if got := cap.urls(); len(got) != 0 {
		t.Fatalf("disabled client sent %d requests, want 0", len(got))
	}
}

// The validation file exists only while the feature is on and the key is
// well-formed; a malformed key must not be published to the web.
func TestKeyFileOnlyWhileActive(t *testing.T) {
	c := activeClient("")
	if _, ok := c.KeyFile(); !ok {
		t.Fatal("active client with well-formed key should serve the key file")
	}
	c.Enabled = func() bool { return false }
	if _, ok := c.KeyFile(); ok {
		t.Fatal("disabled client must not serve the key file")
	}
	c.Enabled = func() bool { return true }
	c.Key = "short"
	if _, ok := c.KeyFile(); ok {
		t.Fatal("malformed key must not be served")
	}
}

// The protocol caps a request at 10 URLs; 25 must go out as 10/10/5.
func TestPushBatchesOfTen(t *testing.T) {
	var cap capture
	srv := httptest.NewServer(cap.handler())
	defer srv.Close()
	urls := make([]string, 25)
	for i := range urls {
		urls[i] = "https://skins.example.com/skinlib/" + string(rune('a'+i))
	}
	activeClient(srv.URL).Push(context.Background(), urls)
	got := cap.urls()
	if len(got) != 3 || len(got[0]) != 10 || len(got[1]) != 10 || len(got[2]) != 5 {
		t.Fatalf("batches = %v, want 10/10/5", got)
	}
}

// Engine-side failures are swallowed with a log line; a 500 must not panic
// and must not stop later batches.
func TestPushFailureIsSilent(t *testing.T) {
	var cap capture
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.handler().ServeHTTP(w, r)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	urls := make([]string, 15)
	for i := range urls {
		urls[i] = "https://skins.example.com/skinlib/1"
	}
	activeClient(srv.URL).Push(context.Background(), urls)
	if got := cap.urls(); len(got) != 2 {
		t.Fatalf("batches attempted = %d, want 2 despite failures", len(got))
	}
}

// statusSequence answers each request with the next status code and records
// the URL list it received; once the codes run out it answers 200.
type statusSequence struct {
	mu    sync.Mutex
	n     int
	codes []int
	body  [][]string
}

func (s *statusSequence) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URLList []string `json:"urlList"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		s.mu.Lock()
		s.body = append(s.body, payload.URLList)
		code := http.StatusOK
		if s.n < len(s.codes) {
			code = s.codes[s.n]
		}
		s.n++
		s.mu.Unlock()
		w.WriteHeader(code)
	})
}

func (s *statusSequence) urls() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.body...)
}

func testURLs(n int) []string {
	urls := make([]string, n)
	for i := range urls {
		urls[i] = "https://skins.example.com/skinlib/" + strconv.Itoa(i+1)
	}
	return urls
}

// Submit reports batch counts so a manual run can tell the operator what
// actually left the box, unlike Push which is deliberately silent.
func TestSubmitChunksAndCounts(t *testing.T) {
	seq := &statusSequence{}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	accepted, failed, first := activeClient(srv.URL).Submit(context.Background(), testURLs(25), 10)
	if accepted != 3 || failed != 0 || first != 0 {
		t.Fatalf("Submit = %d accepted, %d failed, first %d; want 3/0/0", accepted, failed, first)
	}
	got := seq.urls()
	if len(got) != 3 || len(got[0]) != 10 || len(got[1]) != 10 || len(got[2]) != 5 {
		t.Fatalf("batches = %v, want 10/10/5", got)
	}
}

func TestSubmitContinuesAfterFailedChunk(t *testing.T) {
	seq := &statusSequence{codes: []int{200, 500, 200}}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	accepted, failed, first := activeClient(srv.URL).Submit(context.Background(), testURLs(25), 10)
	if accepted != 2 || failed != 1 || first != 500 {
		t.Fatalf("Submit = %d accepted, %d failed, first %d; want 2/1/500", accepted, failed, first)
	}
	if got := seq.urls(); len(got) != 3 {
		t.Fatalf("batches attempted = %d, want 3 (a failed batch must not stop later ones)", len(got))
	}
}

func TestSubmitReportsFirstFailStatus(t *testing.T) {
	seq := &statusSequence{codes: []int{200, 429, 503}}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	_, failed, first := activeClient(srv.URL).Submit(context.Background(), testURLs(25), 10)
	if failed != 2 || first != 429 {
		t.Fatalf("Submit failed=%d first=%d, want 2/429 (the first failure wins)", failed, first)
	}
}

func TestSubmitTransportErrorCountsAsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	endpoint := srv.URL
	srv.Close()
	accepted, failed, first := activeClient(endpoint).Submit(context.Background(), testURLs(1), 10)
	if accepted != 0 || failed != 1 || first != 0 {
		t.Fatalf("Submit = %d accepted, %d failed, first %d; want 0/1/0 for a transport error", accepted, failed, first)
	}
}

func TestSubmitNoURLsSendsNothing(t *testing.T) {
	seq := &statusSequence{}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	accepted, failed, first := activeClient(srv.URL).Submit(context.Background(), nil, 10)
	if accepted != 0 || failed != 0 || first != 0 || len(seq.urls()) != 0 {
		t.Fatalf("empty Submit = %d/%d/%d with %d requests, want 0/0/0 and none",
			accepted, failed, first, len(seq.urls()))
	}
}

func TestSubmitZeroBatchFallsBackToMaxBatch(t *testing.T) {
	seq := &statusSequence{}
	srv := httptest.NewServer(seq.handler())
	defer srv.Close()
	accepted, failed, _ := activeClient(srv.URL).Submit(context.Background(), testURLs(15), 0)
	if accepted != 2 || failed != 0 {
		t.Fatalf("Submit = %d/%d, want 2/0", accepted, failed)
	}
	if got := seq.urls(); len(got) != 2 || len(got[0]) != MaxBatch || len(got[1]) != 5 {
		t.Fatalf("batches = %v, want 10/5", got)
	}
}

func TestReadyMirrorsActive(t *testing.T) {
	c := activeClient("")
	if !c.Ready() {
		t.Fatal("well-formed active client should be ready")
	}
	c.Enabled = func() bool { return false }
	if c.Ready() {
		t.Fatal("disabled client must not be ready")
	}
	c.Enabled = func() bool { return true }
	c.Key = "short"
	if c.Ready() {
		t.Fatal("malformed key must not be ready")
	}
}

// The async wrapper delivers on its bounded goroutine.
func TestPushAsyncEventuallyDelivers(t *testing.T) {
	var cap capture
	srv := httptest.NewServer(cap.handler())
	defer srv.Close()
	activeClient(srv.URL).PushAsync([]string{"https://skins.example.com/skinlib/9"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(cap.urls()) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("PushAsync delivered nothing within 2s")
}
