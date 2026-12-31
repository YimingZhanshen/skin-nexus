package plugin

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestConcurrentRuntimeErrorsAndList(t *testing.T) {
	rt := &runtime{}
	m := &Manager{
		order:     []string{"demo"},
		instances: map[string]*instance{"demo": {rt: rt}},
	}
	var calls atomic.Int32
	rt.logSink = func(string) {
		// A host logger may inspect the plugin that just failed.
		s := m.List()[0]
		n := len(s.Logs)
		if n == 0 || n > 64 || s.Logs[n-1] != "[error] "+s.LastError {
			t.Errorf("inconsistent error snapshot: %d lines, last error %q", n, s.LastError)
		}
		calls.Add(1)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 80 {
				rt.record(fmt.Errorf("failure %d-%d", i, j))
			}
		})
	}
	wg.Wait()
	if calls.Load() != 640 || len(m.List()[0].Logs) != 64 {
		t.Fatal("lost callback or incorrect log retention")
	}
}
