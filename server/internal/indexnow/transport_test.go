package indexnow

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestReuseConnectionAndStopOnCancel(t *testing.T) {
	var calls atomic.Int32
	var peers = make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		peers <- r.RemoteAddr
		w.Write([]byte("accepted"))
	}))
	defer srv.Close()
	c := activeClient(srv.URL)
	if ok, failed, _ := c.Submit(t.Context(), []string{"one", "two"}, 1); ok != 2 || failed != 0 {
		t.Fatal(ok, failed)
	}
	if calls.Load() != 2 || <-peers != <-peers {
		t.Fatal("connection was not reused")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, failed, _ := c.Submit(ctx, []string{"one", "two", "three"}, 2); ok != 0 || failed != 2 || calls.Load() != 2 {
		t.Fatal(ok, failed, calls.Load())
	}
}
