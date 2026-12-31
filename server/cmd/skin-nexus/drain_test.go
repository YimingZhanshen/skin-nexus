package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMaintenanceCancellationWhileRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		runMaintenanceLoop(ctx, time.Millisecond, func(pass context.Context) {
			if _, ok := pass.Deadline(); !ok {
				t.Error("no timeout for cleanup")
			}
			close(started)
			<-pass.Done()
		})
		close(stopped)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not start")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not stop")
	}
}

func TestDrainHTTPFinishesOrForcesClose(t *testing.T) {
	for _, force := range []bool{false, true} {
		started, done, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			defer close(done)
			select {
			case <-release:
				w.WriteHeader(http.StatusNoContent)
			case <-r.Context().Done():
				if !force {
					t.Error("graceful drain cancelled an active request")
				}
			}
		}))
		defer srv.Close()
		response := make(chan int, 1)
		go func() {
			resp, err := srv.Client().Get(srv.URL)
			if err != nil {
				response <- 0
				return
			}
			resp.Body.Close()
			response <- resp.StatusCode
		}()
		<-started
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if force {
			cancel()
		} else {
			srv.Config.RegisterOnShutdown(func() { close(release) })
		}
		err := drainHTTP(ctx, srv.Config)
		cancel()
		if force && !errors.Is(err, context.Canceled) || !force && err != nil {
			t.Fatal("unexpected shutdown", force, err)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("handler still running")
		}
		if code := <-response; !force && code != http.StatusNoContent {
			t.Fatal(code)
		}
	}
}
