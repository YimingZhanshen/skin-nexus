package ratelimit

import (
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestShortMapKeysDoNotPinRequestBody(t *testing.T) {
	key := strings.TrimSpace(strings.Repeat(" ", 1<<20) + "short")
	l := New(4, time.Minute, 4, time.Minute)
	defer l.Stop()
	for range 2 {
		if !l.Allow(key) {
			t.Fatal("unexpected denial")
		}
		l.Fail(key)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	check := func(stored string) {
		if stored != key || unsafe.StringData(stored) == unsafe.StringData(key) {
			t.Fatal("key retained request backing string")
		}
	}
	for k := range l.requests {
		check(k)
	}
	for k := range l.fails {
		check(k)
	}
	check(l.unlocked.Front().Value.(string))
	l.rejectCapacityLocked(Key(key))
	for k := range l.rejected {
		check(k)
	}
}
