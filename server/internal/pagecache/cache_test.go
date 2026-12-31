package pagecache

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSaveDuringReadAndCancelledWaiter(t *testing.T) {
	var c Cache[int]
	read, finish := make(chan struct{}), make(chan struct{})
	done := make(chan int, 1)
	go func() {
		v, _ := c.Get(t.Context(), time.Minute, func(context.Context) (int, error) { close(read); <-finish; return 1, nil })
		done <- v
	}()
	<-read
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Get(ctx, time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("wait: %v", err)
	}
	c.Invalidate()
	if v, err := c.Get(t.Context(), time.Minute, func(context.Context) (int, error) { return 2, nil }); err != nil || v != 2 {
		t.Fatalf("new read %d %v", v, err)
	}
	close(finish)
	if v := <-done; v != 1 {
		t.Fatal(v)
	}
	if v, _ := c.Get(t.Context(), time.Minute, nil); v != 2 {
		t.Fatal("stale read replaced saved data")
	}
}
