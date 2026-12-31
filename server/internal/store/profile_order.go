package store

import (
	"context"
	"sync"
)

// OrderProfileCommit scopes one mutation and its post-commit enqueue. The
// caller must defer release, including on rollback. Use the returned context
// only for that mutation. No queue work or waiting happens in a transaction.
func OrderProfileCommit(parent context.Context) (context.Context, func()) {
	turn := &profileTurn{}
	return context.WithValue(parent, profileTurnKey{}, turn), turn.release
}

type profileTurnKey struct{}

type profileOrder struct {
	mu   sync.Mutex
	tail map[string]chan struct{}
}

type profileTurn struct {
	order *profileOrder
	keys  []string
	after []chan struct{}
	done  chan struct{}
}

// Called while the writer still owns the UUID rows. The next writer can
// commit before our caller resumes, but cannot submit its notification first.
func (m *Mysql) reserveProfiles(ctx context.Context, keys ...string) {
	t, _ := ctx.Value(profileTurnKey{}).(*profileTurn)
	if t == nil || len(keys) == 0 {
		return
	}
	o := &m.publications
	t.order, t.keys, t.done = o, keys, make(chan struct{})
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tail == nil {
		o.tail = make(map[string]chan struct{})
	}
	for _, key := range keys {
		if prev := o.tail[key]; prev != nil && prev != t.done {
			t.after = append(t.after, prev)
		}
		o.tail[key] = t.done
	}
}

// Wait only for earlier producers to enqueue, never for the hub. Edges
// always lead to an earlier reservation, including multi-profile deletions.
func (t *profileTurn) wait() {
	for _, prev := range t.after {
		<-prev
	}
	t.after = nil
}

func (t *profileTurn) release() {
	if t.done == nil {
		return
	}
	t.wait()
	o := t.order
	o.mu.Lock()
	for _, key := range t.keys {
		if o.tail[key] == t.done {
			delete(o.tail, key)
		}
	}
	o.mu.Unlock()
	close(t.done)
	*t = profileTurn{}
}
