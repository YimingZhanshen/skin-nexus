// Package ratelimit provides the auth-endpoint protection layer (P1
// ygg_rate_limit, chosen design 2026-10-23: sliding-window per IP +
// consecutive-failure lockout per identifier — the Laravel/Cloudflare-style
// mainstream, in-memory with bounded sweep; single-instance deployment model,
// no external dependency).
//
// Two independent key spaces (callers prefix keys):
//
//	ip:1.2.3.4 — request sliding window (Allow): catches resource abuse;
//	id:bob     — consecutive-failure lockout (Fail/Succeed/Locked): catches
//	             targeted password guessing even from rotating IPs.
//
// Failures do NOT lock IPs (shared NAT would punish everyone); window hits
// do NOT lock identifiers. Thresholds come from the settings panel at boot.
package ratelimit

import (
	"container/list"
	"sync"
	"time"
)

type failRec struct {
	count       int
	windowStart int64
	lockedUntil int64
	queued      *list.Element
}

// Limiter is a sliding-window + failure-lockout rate limiter. Timestamps
// are milliseconds (UnixMilli) — Seconds() truncation silently zeroed
// sub-second windows in tests.
type Limiter struct {
	Windows
	fails map[string]failRec
	// Only unlocked records are candidates for eviction. Window creation
	// order gives O(1) eviction even under a stream of distinct logins.
	unlocked      list.List
	nextFailSweep int64
	done          chan struct{}
	maxReqs       int
	window        time.Duration
	failMax       int
	failWin       time.Duration
	stop          chan struct{}
	stopOnce      sync.Once
}

// New builds a limiter and starts its sweeper. Non-positive maxReqs or
// failMax disables that layer (zero = off). Non-positive window/failWin are
// clamped (review B P2: a zero window panicked the sweeper ticker, and a
// zero failWin silently killed the lockout layer).
func New(maxReqs int, window time.Duration, failMax int, failWin time.Duration) *Limiter {
	if window <= 0 {
		window = time.Minute
	}
	if failWin <= 0 {
		failWin = 15 * time.Minute
	}
	l := &Limiter{
		done:    make(chan struct{}),
		fails:   make(map[string]failRec),
		maxReqs: maxReqs,
		window:  window,
		failMax: failMax,
		failWin: failWin,
		stop:    make(chan struct{}),
	}
	if maxReqs > 0 && failMax > 0 {
		l.rejected = make(map[string]struct{})
	}
	go l.sweepLoop()
	return l
}

// Allow reports whether a request may proceed for key (sliding window of
// maxReqs per window) and records the hit when allowed.
func (l *Limiter) Allow(key string) bool {
	return l.Take(key, l.maxReqs, l.window)
}

// Fail records one failed credential attempt for key (identifier space).
// failMax failures inside failWin lock the key until the window elapses.
func (l *Limiter) Fail(key string) {
	if l.failMax <= 0 {
		return
	}
	key = Key(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now().UnixMilli()
	win := l.failWin.Milliseconds()
	l.sweepFailsOnPressureLocked(now)
	f, ok := l.fails[key]
	if now < f.lockedUntil {
		return
	}
	if !ok || now >= f.windowStart+win {
		if ok {
			l.forgetLocked(key)
		} else if len(l.fails) >= MaxKeys {
			oldest := l.unlocked.Front()
			if oldest == nil {
				return // never evict an active lock
			}
			l.forgetLocked(oldest.Value.(string))
		}
		f = failRec{windowStart: now}
	}
	f.count++
	if f.count >= l.failMax {
		if f.queued != nil {
			l.unlocked.Remove(f.queued)
			f.queued = nil
		}
		f.lockedUntil = now + win
	} else if f.queued == nil {
		f.queued = l.unlocked.PushBack(key)
	}
	l.fails[key] = f
}

// Locked reports an account lock or a capacity denial for this exact
// request key. Callers use separate ip: and id: namespaces.
func (l *Limiter) Locked(key string) bool {
	return l.RetryAfter(key) > 0
}

// Succeed clears failure state for key after a valid credential check.
func (l *Limiter) Succeed(key string) {
	key = Key(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forgetLocked(key)
	delete(l.rejected, key)
}

func (l *Limiter) forgetLocked(key string) {
	if e := l.fails[key].queued; e != nil {
		l.unlocked.Remove(e)
	}
	delete(l.fails, key)
}

// RetryAfter feeds the 429 Retry-After header. A full failure table alone
// says nothing about an unknown account, even when every entry is locked.
func (l *Limiter) RetryAfter(key string) time.Duration {
	key = Key(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now().UnixMilli()
	l.sweepFailsOnPressureLocked(now)
	until := l.fails[key].lockedUntil
	if _, denied := l.rejected[key]; denied {
		until = max(until, l.nextPressureSweep)
	}
	return time.Duration(max(0, until-now)) * time.Millisecond
}

// sweepLoop drops stale request timestamps and expired failure records so
// memory stays bounded by active keys.
func (l *Limiter) sweepLoop() {
	defer close(l.done)
	t := time.NewTicker(min(l.window, l.failWin, 30*time.Second))
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case now := <-t.C:
			l.sweep(now.UnixMilli())
		}
	}
}

func (l *Limiter) sweep(now int64) {
	l.Windows.Sweep(now)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepFailsLocked(now)
}

func (l *Limiter) sweepFailsOnPressureLocked(now int64) {
	if len(l.fails) >= MaxKeys && now >= l.nextFailSweep {
		l.nextFailSweep = now + sweepIntervalMS
		l.sweepFailsLocked(now)
	}
}

func (l *Limiter) sweepFailsLocked(now int64) {
	win := l.failWin.Milliseconds()
	for k, f := range l.fails {
		if f.lockedUntil <= now && now >= f.windowStart+win {
			l.forgetLocked(k)
		}
	}
}

// Stop halts the sweeper; idempotent (review B P2: double close panicked).
func (l *Limiter) Stop() {
	l.stopOnce.Do(func() { close(l.stop) })
	<-l.done
}
