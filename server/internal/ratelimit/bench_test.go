package ratelimit

import (
	"testing"
	"time"
)

func BenchmarkDeniedIP(b *testing.B) {
	l := New(120, time.Hour, 5, time.Minute)
	defer l.Stop()
	for range 120 {
		l.Allow("ip:busy")
	}
	for b.Loop() {
		if l.Allow("ip:busy") {
			b.Fatal("unexpected admission")
		}
	}
}
