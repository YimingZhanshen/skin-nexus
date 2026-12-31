package pagecache

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestLeaderCancellationOnlyStopsItsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Cache[int]
		type key struct{}
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "site"))
		defer cancel()
		start, release := make(chan struct{}), make(chan struct{})
		leader := make(chan error, 1)
		go func() {
			_, err := c.Get(ctx, time.Minute, func(shared context.Context) (int, error) {
				close(start)
				<-release
				if d, ok := shared.Deadline(); !ok || time.Until(d) != 5*time.Second || shared.Value(key{}) != "site" {
					t.Error("lost read deadline or request value")
				}
				return 42, shared.Err()
			})
			leader <- err
		}()
		<-start
		go func() {
			if got, err := c.Get(t.Context(), time.Minute, nil); got != 42 || err != nil {
				t.Errorf("follower got %d, %v", got, err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-leader:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("leader got %v", err)
			}
		default:
			t.Error("leader still waiting for read")
		}
		close(release)
		synctest.Wait()
		if got, err := c.Get(t.Context(), time.Minute, nil); got != 42 || err != nil {
			t.Fatalf("cache got %d, %v", got, err)
		}
	})
}

func TestFetchPanicReportedToAllWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Cache[int]
		release := make(chan struct{})
		calls := 0
		for range 3 {
			go func() {
				_, err := c.Get(t.Context(), time.Minute, func(context.Context) (int, error) {
					calls++
					<-release
					panic("bad read")
				})
				if err == nil {
					t.Error("panic reported as success")
				}
			}()
		}
		synctest.Wait()
		close(release)
		synctest.Wait()
		if calls != 1 || c.pending != nil || !c.at.IsZero() {
			t.Fatalf("calls %d, pending %t, cached %t", calls, c.pending != nil, !c.at.IsZero())
		}
		if v, err := c.Get(t.Context(), time.Minute, func(context.Context) (int, error) { return 7, nil }); v != 7 || err != nil {
			t.Fatalf("retry got %d, %v", v, err)
		}
		if v, err := c.Get(t.Context(), 0, func(context.Context) (int, error) { return 0, errors.New("offline") }); v != 7 || err != nil {
			t.Fatalf("stale fallback got %d, %v", v, err)
		}
		if _, err := c.Get(t.Context(), 0, func(context.Context) (int, error) { panic("bad refresh") }); err == nil {
			t.Fatal("stale value masked panic")
		}
	})
}
