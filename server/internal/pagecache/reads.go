package pagecache

import (
	"context"
	"sync"
	"time"
)

// Reads owns detached cache and singleflight fetches for one SQL pool.
// Admission and shutdown share a lock so even a delayed singleflight
// callback cannot start a query after Shutdown has returned.
type Reads struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	active  sync.WaitGroup
}

func ReadsFor(store any) *Reads {
	if owner, ok := store.(interface{ SharedReads() *Reads }); ok {
		return owner.SharedReads()
	}
	return nil
}

// Start keeps request values, but uses the process lifetime and a separate
// five-second deadline. Lightweight, non-SQL caches may omit the owner.
func (r *Reads) Start(parent context.Context) (context.Context, context.CancelFunc, error) {
	return r.StartTimeout(parent, 5*time.Second)
}

// StartTimeout admits detached work with a caller-specific I/O budget.
func (r *Reads) StartTimeout(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc, error) {
	return r.StartDeadline(parent, time.Now().Add(budget))
}

// StartDeadline preserves an absolute deadline even if admission is delayed.
func (r *Reads) StartDeadline(parent context.Context, deadline time.Time) (context.Context, context.CancelFunc, error) {
	if r == nil {
		ctx, cancel := context.WithDeadline(context.WithoutCancel(parent), deadline)
		return ctx, cancel, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return nil, nil, context.Canceled
	}
	if r.ctx == nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(parent), deadline)
	stop := context.AfterFunc(r.ctx, cancel)
	r.active.Add(1)
	return ctx, sync.OnceFunc(func() { stop(); cancel(); r.active.Done() }), nil
}

func (r *Reads) Shutdown() {
	r.mu.Lock()
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
	r.active.Wait()
}
