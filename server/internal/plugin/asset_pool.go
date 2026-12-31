package plugin

import (
	"context"
	"crypto/sha256"
	"sync"
)

// Share only overlapping responses. Once the last writer returns there is
// nothing to evict, and slow clients remain charged even after a hot swap.
var sharedAssets = assetPool{limit: 64 << 20}

// Bound per-response HTTP copy buffers too, even for one hot snapshot.
const maxAssetResponses = 256

type assetKey struct {
	generation     *instance
	path           string
	modified, size int64
	theme          [sha256.Size]byte
}

type assetSnapshot struct {
	ready  chan struct{}
	refs   int
	charge int64
	data   []byte
}

type assetPool struct {
	mu          sync.Mutex
	limit, used int64
	responses   int
	active      map[assetKey]*assetSnapshot
}

func (p *assetPool) acquire(ctx context.Context, key assetKey, frag string, read func([]byte) bool) *assetSnapshot {
	if ctx.Err() != nil {
		return nil
	}
	p.mu.Lock()
	if p.responses >= maxAssetResponses {
		p.mu.Unlock()
		return nil
	}
	s := p.active[key]
	leader := s == nil
	if leader {
		charge := key.size + int64(len(frag))
		if charge > p.limit-p.used {
			p.mu.Unlock()
			return nil
		}
		if p.active == nil {
			p.active = make(map[assetKey]*assetSnapshot)
		}
		s = &assetSnapshot{ready: make(chan struct{}), charge: charge}
		p.active[key] = s
		p.used += charge
	}
	s.refs++
	p.responses++
	p.mu.Unlock()

	if leader {
		body := make([]byte, key.size, s.charge)
		if read(body) {
			if frag != "" {
				body = injectHead(body, frag)
			}
			s.data = body
		}
		close(s.ready)
	} else {
		select {
		case <-s.ready:
		case <-ctx.Done():
			p.release(key, s)
			return nil
		}
	}
	if s.data == nil || ctx.Err() != nil {
		p.release(key, s)
		return nil
	}
	return s
}

func (p *assetPool) release(key assetKey, s *assetSnapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s.refs--
	p.responses--
	if s.refs == 0 {
		p.used -= s.charge
		delete(p.active, key)
	}
}
