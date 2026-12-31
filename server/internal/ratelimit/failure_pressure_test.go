package ratelimit

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func TestFailureFloodCannotLockUnknownAccounts(t *testing.T) {
	l := New(120, 10*time.Minute, 3, 15*time.Minute)
	defer l.Stop()
	for i := range MaxKeys {
		l.Fail("id:missing-" + strconv.Itoa(i))
	}
	const real = "id:member"
	if l.Locked(real) || l.RetryAfter(real) != 0 || !l.Allow("ip:client") {
		t.Fatal("a full table of one-off failures blocked a legitimate login")
	}
	l.Fail("id:attacker")
	if _, ok := l.fails["id:missing-0"]; ok {
		t.Fatal("oldest unlocked failure survived eviction")
	}
	l.Fail("id:attacker")
	l.Fail("id:attacker")
	for i := range MaxKeys {
		l.Fail("id:more-" + strconv.Itoa(i))
	}
	if !l.Locked("id:attacker") || l.RetryAfter("id:attacker") <= 0 || l.Locked(real) {
		t.Fatal("churn released an active lock or denied an unrelated user")
	}
	if len(l.fails) != MaxKeys || l.unlocked.Len() != MaxKeys-1 {
		t.Fatal("failure map and eviction queue diverged")
	}
	l.Succeed("id:more-1")
	if len(l.fails) != MaxKeys-1 || l.unlocked.Len() != MaxKeys-2 {
		t.Fatal("successful login retained a queue entry")
	}
}

func TestFailurePressureSweepsBeforePeriodicCleanup(t *testing.T) {
	for _, check := range []string{"locked", "fail"} {
		t.Run(check, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := New(10, time.Minute, 1, time.Minute)
				defer l.Stop()
				// Fill one second after a tick, so expiry precedes the next
				// sweep by 29 seconds.
				time.Sleep(time.Second)
				for i := range MaxKeys {
					l.Fail("id:" + strconv.Itoa(i))
				}
				if !l.Locked("id:0") || l.Locked("id:unseen") || l.RetryAfter("id:unseen") != 0 {
					t.Fatal("a full table of live locks affected an unrelated account")
				}
				l.Fail("id:unseen")
				if len(l.fails) != MaxKeys || !l.Locked("id:0") {
					t.Fatal("evicted a live lock")
				}
				time.Sleep(time.Minute)
				if check == "locked" {
					if l.Locked("id:0") || len(l.fails) != 0 {
						t.Fatal("Locked left expired records at capacity")
					}
				} else {
					l.Fail("id:new")
					if len(l.fails) != 1 || !l.Locked("id:new") {
						t.Fatal("Fail lost the first post-expiry failure")
					}
				}
			})
		})
	}
}

func TestFailureLockOutlastsCountingWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(0, time.Minute, 2, time.Minute)
		defer l.Stop()
		l.Fail("id:late")
		time.Sleep(50 * time.Second)
		l.Fail("id:late")
		time.Sleep(11 * time.Second)
		// An attempt already in progress when the lock was set must not
		// reset the lock just because the original counting window ended.
		l.Fail("id:late")
		if !l.Locked("id:late") || l.RetryAfter("id:late") != 49*time.Second || l.unlocked.Len() != 0 {
			t.Fatal("a delayed failure reset the active lock")
		}
	})
}

func TestSaturatedBudgetsOnlyReportActualDenials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(2, time.Hour, 1, time.Hour)
		defer l.Stop()
		for i := range MaxKeys {
			k := strconv.Itoa(i)
			if !l.Allow("ip:" + k) {
				t.Fatalf("early denial at %d", i)
			}
			l.Fail("id:" + k)
		}
		if l.Locked("ip:extra") || l.Allow("ip:extra") || !l.Locked("ip:extra") || l.RetryAfter("ip:extra") != time.Second {
			t.Fatal("missing or premature capacity retry hint")
		}
		for i := range 2 * maxRetryKeys {
			if l.Allow("ip:other-" + strconv.Itoa(i)) {
				t.Fatal("retry hint budget bypassed admission")
			}
		}
		if len(l.rejected) > maxRetryKeys || l.Locked("id:extra") || l.RetryAfter("id:extra") != 0 || !l.Allow("ip:0") {
			t.Fatal("capacity denial leaked to unrelated accounts or admitted IPs")
		}
		time.Sleep(time.Second)
		if l.Locked("ip:extra") || !l.Locked("id:0") || l.Locked("id:unseen") {
			t.Fatal("capacity hints outlived their scan interval or disturbed account locks")
		}
	})
}

func BenchmarkFailureTableChurn(b *testing.B) {
	l := New(120, 10*time.Minute, 3, 15*time.Minute)
	defer l.Stop()
	for i := range MaxKeys {
		l.Fail(strconv.Itoa(i))
	}
	n := MaxKeys
	for b.Loop() {
		l.Fail(strconv.Itoa(n))
		n++
	}
}
