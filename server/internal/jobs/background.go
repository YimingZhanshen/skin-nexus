package jobs

import (
	"context"
	"slices"
	"sync"
)

// Background is a bounded, in-memory queue for work which must outlive a
// request. Durable plugin jobs use Store instead. Workers retire on idle.
type Background struct {
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	wg             sync.WaitGroup
	active, limit  int
	size, capacity int
	ready          []*backgroundTask
	tail           map[string]*backgroundTask
	stopped        bool
}

type backgroundTask struct {
	run     func(context.Context)
	keys    []string
	waiting int
	next    []*backgroundTask
}

func NewBackground(workers, backlog int) *Background {
	ctx, cancel := context.WithCancel(context.Background())
	workers = max(1, workers)
	return &Background{
		ctx:      ctx,
		cancel:   cancel,
		limit:    workers,
		capacity: workers + max(0, backlog),
		tail:     make(map[string]*backgroundTask),
	}
}

// Embedded clients without a server lifecycle still share a finite budget.
var embedded = NewBackground(8, 64)

// TryGo never blocks on queue capacity. The caller must account for rejection.
func (g *Background) TryGo(task func(context.Context)) bool {
	return g.TryGoOrdered(nil, task)
}

// TryGoOrdered admits a batch as one task. It waits for the previous
// submission on each of its keys without occupying a worker. Dependencies
// always point forward in admission order, even for overlapping batches.
func (g *Background) TryGoOrdered(keys []string, task func(context.Context)) bool {
	if g == nil {
		g = embedded
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || g.size == g.capacity {
		return false
	}
	t := &backgroundTask{run: task, keys: slices.Clone(keys)}
	g.size++
	for _, key := range t.keys {
		if prev := g.tail[key]; prev != nil && prev != t {
			prev.next = append(prev.next, t)
			t.waiting++
		}
		g.tail[key] = t
	}
	if t.waiting == 0 {
		g.schedule(t)
	}
	return true
}

// Called under mu. Only runnable tasks enter the worker queue.
func (g *Background) schedule(t *backgroundTask) {
	if g.active == g.limit {
		g.ready = append(g.ready, t)
		return
	}
	g.active++
	g.wg.Go(func() { g.run(t) })
}

// TryGoPrepared reserves capacity before doing a synchronous write. The
// worker may start immediately, but it cannot deliver until prepare commits.
// No queue lock is held over I/O. A failed preparation releases the worker
// without sending anything. Shutdown also cancels a pending preparation.
func (g *Background) TryGoPrepared(ctx context.Context, prepare func(context.Context) error, task func(context.Context)) (bool, error) {
	if g == nil {
		g = embedded
	}
	ready := make(chan struct{})
	var committed bool
	if !g.TryGo(func(worker context.Context) {
		<-ready
		if committed {
			task(worker)
		}
	}) {
		return false, nil
	}
	defer close(ready)
	write, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(g.ctx, cancel)
	defer stop()
	if err := prepare(write); err != nil {
		return true, err
	}
	committed = true
	return true, nil
}

func (g *Background) run(task *backgroundTask) {
	for {
		task.run(g.ctx)
		// Test for idle under the admission lock, so an enqueue cannot race the
		// last worker's exit and leave accepted work with no consumer.
		g.mu.Lock()
		g.size--
		for _, key := range task.keys {
			if g.tail[key] == task {
				delete(g.tail, key)
			}
		}
		for _, next := range task.next {
			next.waiting--
			if next.waiting == 0 {
				g.schedule(next)
			}
		}
		if len(g.ready) == 0 {
			g.active--
			g.mu.Unlock()
			return
		}
		task, g.ready[0] = g.ready[0], nil
		g.ready = g.ready[1:]
		g.mu.Unlock()
	}
}

// DrainAfter keeps admission open until all producers have joined. Arm the
// cancellation deadline first, even if a producer itself needs cancellation
// to release a database connection shared with a queue worker.
func (g *Background) DrainAfter(ctx context.Context, producers func() error) error {
	stop := context.AfterFunc(ctx, g.cancel)
	defer stop()
	err := producers()
	g.Shutdown(ctx)
	return err
}

// Shutdown closes admission, allows draining until the shared deadline,
// then signals cancellation and waits for cleanup before the database closes.
func (g *Background) Shutdown(ctx context.Context) {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	stop := context.AfterFunc(ctx, g.cancel)
	g.wg.Wait()
	stop()
	g.cancel()
}
