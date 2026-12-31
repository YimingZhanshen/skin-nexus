package webapi

import (
	"context"
	"errors"
	"net/http"
	"skin-nexus/server/internal/union"
	"sync"
	"testing"
)

func TestUnionLevelConcurrentAndCancelled(t *testing.T) {
	srv, calls := levelHub(t, "3", http.StatusOK)
	out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: srv.URL, MemberKey: "mk-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var c unionLevelCache
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.get(ctx, out); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatal("canceled reader reached hub")
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if level, err := c.get(t.Context(), out); level != 3 || err != nil {
				t.Error(level, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
