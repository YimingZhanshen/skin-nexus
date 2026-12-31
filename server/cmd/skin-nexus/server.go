package main

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// The process owns the ticker. Bound every pass and interrupt active SQL on stop.
func runMaintenanceLoop(ctx context.Context, interval time.Duration, pass func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			bg, cancel := context.WithTimeout(ctx, 2*time.Minute)
			pass(bg)
			cancel()
		}
	}
}

// Server.Close cancels connections but does not join the handlers. Close
// admission before waiting, including for requests already read off a socket.
type requestGate struct {
	next    http.Handler
	mu      sync.Mutex
	stopped bool
	active  sync.WaitGroup
}

func (g *requestGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	g.active.Add(1)
	g.mu.Unlock()
	defer g.active.Done()
	g.next.ServeHTTP(w, r)
}

// A disconnected handler may still be completing a plugin swap. Arm the
// shared deadline before joining handlers, so their detached work also sees
// cancellation. OnceFunc joins cleanup even if the deadline started it.
func drainAndStop(grace context.Context, s *http.Server, stop func()) error {
	join := sync.OnceFunc(stop)
	disarm := context.AfterFunc(grace, join)
	defer disarm()
	drain, cancel := context.WithTimeout(grace, 8*time.Second)
	defer cancel()
	err := drainHTTP(drain, s)
	join()
	return err
}

func drainHTTP(ctx context.Context, s *http.Server) error {
	if g, ok := s.Handler.(*requestGate); ok {
		defer func() {
			g.mu.Lock()
			g.stopped = true
			g.mu.Unlock()
			g.active.Wait()
		}()
	}
	if err := s.Shutdown(ctx); err != nil {
		_ = s.Close()
		return err
	}
	return nil
}

// Keep a generous upload window for shared campus networks, with tighter
// header and keep-alive deadlines for idle connections.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	const budget = 300 * time.Second
	// A socket write deadline alone does not cancel SQL and upstream calls.
	bounded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), budget)
		defer cancel()
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
	return &http.Server{
		Addr:              addr,
		Handler:           &requestGate{next: bounded},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       120 * time.Second,
		WriteTimeout:      budget,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}
