package ratelimit

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCardinalityAndExpiry(t *testing.T) {
	l := New(2, time.Hour, 1, time.Hour)
	defer l.Stop()
	for i := range MaxKeys {
		k := strconv.Itoa(i)
		if !l.Allow(k) {
			t.Fatalf("early denial %d", i)
		}
		l.Fail(k)
	}
	if l.Allow("new") || !l.Locked("new") || l.RetryAfter("new") <= 0 {
		t.Fatal("overflow bypassed limit")
	}
	l.Fail("new")
	if !l.Allow("0") || l.Allow("0") || !l.Locked("0") {
		t.Fatal("active record evicted")
	}
	if len(l.requests) > MaxKeys || len(l.fails) > MaxKeys {
		t.Fatal("unbounded map")
	}
	l.sweep(time.Now().Add(2 * time.Hour).UnixMilli())
	if l.slots != 0 || !l.Allow("new") || l.Locked("new") {
		t.Fatal("expiry did not release budgets")
	}
	l.Stop()
}
func TestSlidingWindowContention(t *testing.T) {
	l := New(32, time.Minute, 0, time.Minute)
	defer l.Stop()
	var wg sync.WaitGroup
	var n atomic.Int32
	key := strings.Repeat("z", 4096)
	for range 128 {
		wg.Go(func() {
			if l.Allow(key) {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 32 || len(Key(key)) > 128 || Key(key) == Key(Key(key)) {
		t.Fatal("quota or key isolation")
	}
	l.mu.Lock()
	l.slots = maxHitSlots
	l.mu.Unlock()
	if l.Allow("new") {
		t.Fatal("hit allocation over budget")
	}
}
