package jobs

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestBackgroundOrderedBatchesDrainAfterProducers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewBackground(2, 3)
		release := make(chan struct{})
		ran := make(chan string, 6)
		submit := func(name string, keys ...string) {
			t.Helper()
			if !q.TryGoOrdered(keys, func(ctx context.Context) {
				if name == "first" {
					<-release
				}
				if ctx.Err() != nil {
					t.Error("ordinary drain canceled task")
				}
				ran <- name
			}) {
				t.Fatal("rejected", name)
			}
		}
		submit("first", "a")
		submit("batch", "a", "b", "a")
		submit("second", "b")
		submit("third", "a", "b")
		submit("unrelated", "c")
		synctest.Wait()
		if len(ran) != 1 || <-ran != "unrelated" {
			t.Fatal("blocked worker or out-of-order delivery")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := q.DrainAfter(t.Context(), func() error {
				submit("late", "a")
				if q.TryGoOrdered([]string{"a"}, nil) {
					t.Error("accepted past capacity")
				}
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		if len(ran) != 0 || q.TryGo(nil) {
			t.Fatal("incorrect drain admission")
		}
		close(release)
		<-done
		for _, want := range []string{"first", "batch", "second", "third", "late"} {
			if got := <-ran; got != want {
				t.Fatal(got, want)
			}
		}
		if len(q.tail) != 0 || q.size != 0 || q.active != 0 {
			t.Fatal("queue retained completed work")
		}
	})
}

func TestBackgroundBoundsAndDrain(t *testing.T) {
	g := NewBackground(2, 1)
	release := make(chan struct{})
	var ran atomic.Int32
	for i := range 4 {
		if got := g.TryGo(func(ctx context.Context) {
			<-release
			if ctx.Err() != nil {
				t.Error("cancelled during normal drain")
			}
			ran.Add(1)
		}); got != (i < 3) {
			t.Fatal("admission", i, got)
		}
	}
	close(release)
	g.Shutdown(t.Context())
	if ran.Load() != 3 || g.TryGo(nil) {
		t.Fatal("shutdown", ran.Load())
	}
}

func TestBackgroundCancelsOnDeadline(t *testing.T) {
	g := NewBackground(1, 1)
	done := make(chan struct{})
	g.TryGo(func(ctx context.Context) { <-ctx.Done(); close(done) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stopped := make(chan struct{})
	go func() { g.Shutdown(ctx); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("worker blocked shutdown")
	}
	select {
	case <-done:
	default:
		t.Fatal("returned before cleanup")
	}
}

func TestBackgroundRaceShutdown(t *testing.T) {
	g := NewBackground(3, 10)
	var wg sync.WaitGroup
	var accepted, executed atomic.Int32
	for range 64 {
		wg.Go(func() {
			if g.TryGo(func(context.Context) { executed.Add(1) }) {
				accepted.Add(1)
			}
		})
	}
	g.Shutdown(t.Context())
	wg.Wait()
	if accepted.Load() != executed.Load() {
		t.Fatal(accepted.Load(), executed.Load())
	}
}
