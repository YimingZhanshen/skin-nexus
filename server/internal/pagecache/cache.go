// Package pagecache stores immutable, public presentation data only.
package pagecache

import (
	"context"
	"errors"
	"sync"
	"time"
)

type load[T any] struct {
	done  chan struct{}
	value T
	err   error
}

// Cache stores one snapshot. An invalidation detaches an in-flight read so
// a save racing that read cannot repopulate the cache with old settings.
type Cache[T any] struct {
	Reads   *Reads // set before first use
	mu      sync.Mutex
	at      time.Time
	value   T
	pending *load[T]
}

func (c *Cache[T]) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Time{}
	c.pending = nil
	var zero T
	c.value = zero
}

func (c *Cache[T]) Get(ctx context.Context, ttl time.Duration, fetch func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	if !c.at.IsZero() && time.Since(c.at) < ttl {
		v := c.value
		c.mu.Unlock()
		return v, nil
	}
	p := c.pending
	if p == nil {
		read, done, err := c.Reads.Start(ctx)
		if err != nil {
			c.mu.Unlock()
			var zero T
			return zero, err
		}
		p = &load[T]{done: make(chan struct{})}
		c.pending = p
		go func() { defer done(); c.fetch(read, p, fetch) }()
	}
	c.mu.Unlock()
	select {
	case <-p.done:
		return p.value, p.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// Each caller owns its wait. The shared read keeps request values but has
// its own deadline, even if the first caller disconnects.
func (c *Cache[T]) fetch(ctx context.Context, p *load[T], fetch func(context.Context) (T, error)) {
	defer func() {
		panicked := recover() != nil
		if panicked {
			p.err = errors.New("pagecache: fetch panicked")
		}
		c.mu.Lock()
		if c.pending == p {
			c.pending = nil
			if p.err == nil {
				c.value, c.at = p.value, time.Now()
			} else if !panicked && !c.at.IsZero() {
				p.value, p.err = c.value, nil
			}
		}
		close(p.done)
		c.mu.Unlock()
	}()
	p.value, p.err = fetch(ctx)
}

// Options allows lightweight stores to implement just the original option port.
func Options(ctx context.Context, st interface {
	GetOption(context.Context, string) (string, bool, error)
}, keys []string) (map[string]string, error) {
	if batch, ok := st.(interface {
		GetOptions(context.Context, []string) (map[string]string, error)
	}); ok {
		return batch.GetOptions(ctx, keys)
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok, err := st.GetOption(ctx, k)
		if err != nil {
			return nil, err
		}
		if ok {
			out[k] = v
		}
	}
	return out, nil
}
