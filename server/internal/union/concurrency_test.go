package union

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnionErrorRedaction(t *testing.T) {
	e := &APIError{Method: "GET", Path: "/query?test=hidden", StatusCode: 502, Body: []byte("hidden")}
	if strings.Contains(e.Error(), "hidden") {
		t.Fatal("hub query or response logged")
	}
	api := &API{hooks: Hooks{ProfileListFunc: func() (map[string]string, error) { return nil, errors.New("hidden") }}, out: &Outbound{}}
	w := httptest.NewRecorder()
	api.handleSync(w, httptest.NewRequest("POST", "/", nil))
	if w.Code != 500 || strings.Contains(w.Body.String(), "hidden") {
		t.Fatal("raw storage error returned")
	}
}

func TestNonceClaimConcurrent(t *testing.T) {
	hub := genRSA(t, 2048)
	v := newTestVerifier(t, &hub.PublicKey, nil)
	req := signedRequest(t, hub, http.MethodPost, "/x", "{}", time.Now(), "unique")
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if v.Verify([]byte("{}"), req.Header.Get(HeaderMessageSignature), req.Header.Get(HeaderMessageTimestamp), req.Header.Get(HeaderMessageNonce)) == nil {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d copies", accepted.Load())
	}
}

func TestHubCredentialsNeverFollowRedirects(t *testing.T) {
	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Store(true) }))
	defer target.Close()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer hub.Close()
	o, err := NewOutbound(Config{Enabled: true, ApiRoot: hub.URL}, hub.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.ServerList(context.Background()); err == nil || redirected.Load() {
		t.Fatalf("redirect=%t error=%v", redirected.Load(), err)
	}
}
