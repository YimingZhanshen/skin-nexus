package ratelimit

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func TestWindowPressureSweepThrottlesAndReclaimsKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w Windows
		for i := range MaxKeys {
			if !w.Take(strconv.Itoa(i), 1, 250*time.Millisecond) {
				t.Fatalf("denied key %d", i)
			}
		}
		if w.Take("new", 1, time.Minute) {
			t.Fatal("evicted live keys")
		}
		time.Sleep(250 * time.Millisecond)
		if w.Take("new", 1, time.Minute) {
			t.Fatal("repeated pressure scan within one second")
		}
		time.Sleep(750 * time.Millisecond)
		if !w.Take("new", 1, time.Minute) || len(w.requests) != 1 || w.slots != 1 {
			t.Fatalf("key pressure did not release capacity: keys=%d, slots=%d", len(w.requests), w.slots)
		}
	})
}

func TestWindowPressureReclaimsSlotsForGrowth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w Windows
		if !w.Take("hot", 2, time.Second) {
			t.Fatal("initial denial")
		}
		expiring := make([]int64, 1, maxHitSlots-1)
		expiring[0] = time.Now().UnixMilli()
		w.requests["old"] = bucket{hits: expiring, window: 1000}
		w.slots += cap(expiring)
		time.Sleep(time.Second)
		// The longer window keeps the previous hot hit, even though a
		// sweep using its original window would have removed it too.
		if !w.Take("hot", 2, time.Minute) || w.slots != 2 || len(w.requests) != 1 {
			t.Fatalf("slots=%d, keys=%d", w.slots, len(w.requests))
		}
		if w.Take("hot", 2, time.Minute) {
			t.Fatal("sweep reset active quota")
		}
		w.Sweep(time.Now().Add(time.Minute).UnixMilli())
		if w.slots != 0 {
			t.Fatalf("slot accounting drifted: %d", w.slots)
		}
	})
}
