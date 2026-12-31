package plugin

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"skin-nexus/server/internal/ratelimit"
)

// routeLimits is one bounded sweep loop for every plugin route budget. A
// per-route ratelimit.Limiter would start one goroutine per route; this keeps
// the host at O(1) goroutines.
type routeLimits struct {
	windows ratelimit.Windows
	stop    chan struct{}
	once    sync.Once
	done    chan struct{}
}

func newRouteLimits() *routeLimits {
	l := &routeLimits{stop: make(chan struct{}), done: make(chan struct{})}
	go l.sweep()
	return l
}

func (l *routeLimits) close() {
	l.once.Do(func() { close(l.stop) })
	<-l.done
}

func (l *routeLimits) sweep() {
	defer close(l.done)
	// This ticker reclaims idle buckets. Take also reclaims expired routes
	// at capacity, so a one-second quota need not wait for this tick.
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case now := <-t.C:
			l.windows.Sweep(now.UnixMilli())
		}
	}
}

func (l *routeLimits) allow(key string, max int, window time.Duration) bool {
	if l == nil {
		return true
	}
	return l.windows.Take(key, max, window)
}

// parseRateLimit parses "60/m", "10/s", "100/h" into max + window.
func parseRateLimit(s string) (int, time.Duration, bool) {
	parts := strings.SplitN(strings.TrimSpace(s), "/", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	n, err := strconv.Atoi(parts[0])
	if err != nil || n <= 0 || n > 1_000_000 {
		return 0, 0, false
	}
	switch parts[1] {
	case "s":
		return n, time.Second, true
	case "m":
		return n, time.Minute, true
	case "h":
		return n, time.Hour, true
	}
	return 0, 0, false
}
