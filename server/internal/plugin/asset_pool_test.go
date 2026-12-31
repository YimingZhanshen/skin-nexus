package plugin

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type slowAssetWriter struct {
	*httptest.ResponseRecorder
	first   chan<- struct{}
	release <-chan struct{}
}

func TestAssetWaiterCancellationAndGeneration(t *testing.T) {
	p := &assetPool{limit: 16}
	k := assetKey{generation: &instance{}, size: 16, path: "file"}
	entered, release := make(chan struct{}), make(chan struct{})
	result := make(chan *assetSnapshot, 1)
	go func() {
		result <- p.acquire(t.Context(), k, "", func([]byte) bool {
			close(entered)
			<-release
			return true
		})
	}()
	<-entered
	next := k
	next.generation = &instance{}
	never := func([]byte) bool { t.Error("unexpected read"); return false }
	if p.acquire(t.Context(), next, "", never) != nil {
		t.Error("new generation reused an old snapshot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if p.acquire(ctx, k, "", never) != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Error("waiter ignored cancellation")
	}
	close(release)
	s := <-result
	if s == nil || s.refs != 1 {
		t.Fatal("lost leader or retained cancelled reader")
	}
	p.release(k, s)
	if p.used != 0 || p.responses != 0 {
		t.Fatal("leaked reservation")
	}
}

func (w *slowAssetWriter) Write(b []byte) (int, error) {
	if w.first != nil {
		w.first <- struct{}{}
		w.first = nil
		<-w.release
	}
	return len(b), nil
}

func TestAssetSnapshotBudget(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "ui")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	const size = 64 << 10
	for _, name := range []string{"one.bin", "two.bin", "page.html"} {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{instances: map[string]*instance{"demo": {enabled: true, info: Info{Dir: dir, Manifest: Manifest{UI: &UISpec{Assets: "ui"}}}}}}
	pool := &assetPool{limit: size}
	h := m.assetHandler(func(context.Context) string { return "<style></style>" }, pool)
	request := func(method, name, header, value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/plugin-assets/demo/"+name, nil)
		if header != "" {
			r.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const n = 12
	started := make(chan struct{}, n)
	release := make(chan struct{})
	var wg sync.WaitGroup
	finish := sync.OnceFunc(func() { close(release); wg.Wait() })
	defer finish()
	for range n {
		wg.Go(func() {
			w := &slowAssetWriter{httptest.NewRecorder(), started, release}
			h.ServeHTTP(w, httptest.NewRequest("GET", "/plugin-assets/demo/one.bin", nil))
			if w.Code != 200 {
				t.Error("shared request", w.Code)
			}
		})
	}
	for range n {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("response did not start")
		}
	}
	if pool.used != size || len(pool.active) != 1 || pool.responses != n {
		t.Fatal("wrong memory charge")
	}
	for _, s := range pool.active {
		if s.refs != n || cap(s.data) != size {
			t.Fatal("responses did not share one backing array")
		}
	}
	if w := request("GET", "two.bin", "", ""); w.Code != 503 {
		t.Fatal("budget not enforced", w.Code)
	}
	// With no remaining capacity even a one-byte reservation would fail.
	for _, file := range []string{"two.bin", "page.html"} {
		w := request("HEAD", file, "", "")
		tag := w.Header().Get("ETag")
		if w.Code != 200 || tag == "" || w.Body.Len() != 0 {
			t.Fatal("HEAD read body", file, w.Code)
		}
		if got := request("GET", file, "If-None-Match", `"other", `+tag); got.Code != 304 || got.Body.Len() != 0 {
			t.Fatal("ETag conditional read body", file, got.Code)
		}
		if file == "two.bin" {
			if w.Header().Get("Content-Length") != "65536" {
				t.Fatal("wrong size")
			}
			if got := request("GET", file, "If-Modified-Since", w.Header().Get("Last-Modified")); got.Code != 304 || got.Body.Len() != 0 {
				t.Fatal("date conditional read body", got.Code)
			}
		}
	}
	// No open directory or file handle can follow a slow writer on Windows.
	if err := os.Rename(root, root+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+"-saved", root); err != nil {
		t.Fatal(err)
	}
	finish()
	if pool.used != 0 || len(pool.active) != 0 {
		t.Fatal("leaked asset charge")
	}
	if w := request("GET", "two.bin", "Range", "bytes=4-12"); w.Code != 206 || w.Body.Len() != 9 {
		t.Fatal("range or release", w.Code)
	}
}
