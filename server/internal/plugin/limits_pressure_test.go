package plugin

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"skin-nexus/server/internal/ratelimit"
)

func TestPluginLimitReopensBeforeIdleSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newRouteLimits()
		defer l.close()
		for i := range ratelimit.MaxKeys {
			if !l.allow(strconv.Itoa(i), 10, time.Second) {
				t.Fatalf("early denial at %d", i)
			}
		}
		if l.allow("new", 10, time.Second) {
			t.Fatal("admitted key above capacity")
		}
		time.Sleep(time.Second)
		if !l.allow("new", 10, time.Second) {
			t.Fatal("expired keys still consume route quota")
		}
	})
}
