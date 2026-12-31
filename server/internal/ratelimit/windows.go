package ratelimit

import (
	"crypto/sha256"
	"strings"
	"sync"
	"time"
)

// The key and backing array budgets are independent. A stream of single
// hits and one hot key with an extreme configured limit must both fit.
// Never evict an active bucket to admit a new key: that resets its quota.
const (
	MaxKeys         = 1 << 16
	maxHitSlots     = 2 << 20 // 16 MiB of int64 backing arrays per Windows
	sweepIntervalMS = int64(time.Second / time.Millisecond)
	maxRetryKeys    = 1024 // bounded retry hints, never an admission decision
)

type bucket struct {
	hits   []int64
	window int64
}
type Windows struct {
	mu                sync.Mutex
	requests          map[string]bucket
	slots             int
	nextPressureSweep int64
	rejected          map[string]struct{} // optional, for Limiter.RetryAfter
}

// Key bounds retained identifiers. A leading NUL separates hashed keys
// from the ordinary short IP and account keys.
func Key(key string) string {
	if len(key) <= 128 && (len(key) == 0 || key[0] != 0) {
		// Even a tiny TrimSpace result can pin an entire request body.
		return strings.Clone(key)
	}
	sum := sha256.Sum256([]byte(key))
	return "\x00" + string(sum[:])
}

// Take accepts changing per-route limits. Hashing bounds retained key size
// even when the identifier came from a large request body.
func (w *Windows) Take(key string, limit int, window time.Duration) bool {
	if limit <= 0 || window <= 0 {
		return true
	}
	id := Key(key)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.requests == nil {
		w.requests = make(map[string]bucket)
	}
	// Take the timestamp inside the lock so concurrent arrivals stay ordered.
	now := time.Now().UnixMilli()
	b, ok := w.requests[id]
	if !ok && len(w.requests) >= MaxKeys {
		w.sweepOnPressureLocked(now)
		if len(w.requests) >= MaxKeys {
			return w.rejectCapacityLocked(id)
		}
	}
	oldWindow := b.window
	b.window = window.Milliseconds()
	oldLen := len(b.hits)
	b.expire(now)
	if len(b.hits) >= limit {
		if oldLen != len(b.hits) || oldWindow != b.window {
			w.requests[id] = b
		}
		return false
	}
	if len(b.hits) == cap(b.hits) {
		n := min(limit, max(1, 2*len(b.hits)))
		growth := n - cap(b.hits)
		if w.slots+growth > maxHitSlots {
			// A route may have switched to a longer window. The sweep
			// must see it before deciding whether this bucket is stale.
			if ok && b.window != oldWindow {
				w.requests[id] = b
			}
			w.sweepOnPressureLocked(now)
			if w.slots+growth > maxHitSlots {
				return w.rejectCapacityLocked(id)
			}
		}
		w.slots += growth
		hits := make([]int64, len(b.hits), n)
		copy(hits, b.hits)
		b.hits = hits
	}
	b.hits = append(b.hits, now)
	w.requests[id] = b
	delete(w.rejected, id)
	return true
}

// Callers querying a denied request key can retry at the next pressure
// sweep. Losing an excess hint never admits a request above either budget.
func (w *Windows) rejectCapacityLocked(id string) bool {
	if w.rejected != nil && len(w.rejected) < maxRetryKeys {
		w.rejected[id] = struct{}{}
	}
	return false
}

func (b *bucket) expire(now int64) {
	cut := now - b.window
	n := 0
	for n < len(b.hits) && b.hits[n] <= cut {
		n++
	}
	if n > 0 {
		b.hits = b.hits[:copy(b.hits, b.hits[n:])]
	}
}

func (w *Windows) Sweep(now int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sweepLocked(now)
}

// Both budgets share one full scan per second under sustained pressure.
func (w *Windows) sweepOnPressureLocked(now int64) {
	if now >= w.nextPressureSweep {
		w.nextPressureSweep = now + sweepIntervalMS
		w.sweepLocked(now)
	}
}

func (w *Windows) sweepLocked(now int64) {
	clear(w.rejected)
	for id, b := range w.requests {
		b.expire(now)
		if len(b.hits) == 0 {
			w.slots -= cap(b.hits)
			delete(w.requests, id)
		} else {
			w.requests[id] = b
		}
	}
}
