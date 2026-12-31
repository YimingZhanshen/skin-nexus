package main

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"net/http"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"skin-nexus/server/internal/avatargen"
	"skin-nexus/server/internal/pagecache"
	"skin-nexus/server/internal/texture"
)

// Cap simultaneous full HD decodes even when every request has a different
// key. An individual legacy sheet can expand to tens of MiB before rendering.
var renderSlots = make(chan struct{}, min(runtime.GOMAXPROCS(0), 4))

// Cap the distinct cold keys waiting for a renderer. Identical requests
// join the existing flight without consuming another slot.
var renderAdmission = make(chan struct{}, cap(renderSlots)+32)

type renderSpec struct {
	kind, hash            string
	size                  int
	slim, threeD, private bool
}
type renderedPNG struct {
	key  string
	tag  string
	body []byte
}
type renderCache struct {
	group   singleflight.Group
	work    pagecache.Reads
	mu      sync.Mutex
	recent  list.List
	entries map[string]*list.Element
}

func (c *renderCache) lookup(key string) *renderedPNG {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		c.recent.MoveToFront(e)
		return e.Value.(*renderedPNG)
	}
	return nil
}

func (c *renderCache) store(p *renderedPNG) {
	// At most 16 MiB of encoded data. Larger viewer sheets and private
	// renders can share concurrent work but are never retained.
	if cap(p.body) > 128<<10 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	if c.entries[p.key] != nil {
		return
	}
	if c.recent.Len() >= 128 {
		e := c.recent.Back()
		delete(c.entries, e.Value.(*renderedPNG).key)
		c.recent.Remove(e)
	}
	c.entries[p.key] = c.recent.PushFront(p)
}

// Visibility, cookies and plugin redirects are checked by the caller on
// every request. A cache hit must still observe deletion of the source file.
func (d *avatarDeps) existingRender(hash string, p *renderedPNG) (*renderedPNG, error) {
	if hash != "" {
		f, err := d.ts.Open(hash)
		if err != nil {
			// The file check ran without the LRU lock. A re-upload may
			// already have populated a new render under the same key.
			c := &d.renders
			c.mu.Lock()
			if e := c.entries[p.key]; e != nil && e.Value == p {
				delete(c.entries, p.key)
				c.recent.Remove(e)
			}
			c.mu.Unlock()
			return nil, err
		}
		f.Close()
	}
	return p, nil
}

func (d *avatarDeps) renderPNG(ctx context.Context, s renderSpec) (*renderedPNG, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s/%s/%s/%d/%t/%t/%t", avatargen.RenderVersion, s.kind, s.hash, s.size, s.slim, s.threeD, s.private)
	if hit := d.renders.lookup(key); hit != nil {
		return d.existingRender(s.hash, hit)
	}
	ch := d.renders.group.DoChan(key, func() (any, error) {
		// The first caller can disconnect while other callers still need
		// this result. The server owns the shared callback until it exits.
		work, finish, err := d.renders.work.StartTimeout(ctx, 5*time.Second)
		if err != nil {
			return nil, err
		}
		defer finish()
		if hit := d.renders.lookup(key); hit != nil {
			return d.existingRender(s.hash, hit)
		}
		select {
		case renderAdmission <- struct{}{}:
			defer func() { <-renderAdmission }()
		default:
			return nil, context.DeadlineExceeded
		}
		select {
		case renderSlots <- struct{}{}:
			defer func() { <-renderSlots }()
		case <-work.Done():
			return nil, work.Err()
		}
		if err := work.Err(); err != nil {
			return nil, err
		}
		var img *image.NRGBA
		if s.hash == "" && s.kind == "avatar" {
			var err error
			img, err = avatargen.DefaultAvatar(s.size, s.threeD)
			if err != nil {
				return nil, err
			}
		} else {
			f, err := d.ts.Open(s.hash)
			if err != nil {
				return nil, err
			}
			skin, err := avatargen.LoadSkinReader(f)
			f.Close()
			if err != nil {
				return nil, err
			}
			switch s.kind {
			case "avatar":
				img = avatargen.RenderAvatar(skin, s.size, s.threeD)
			case "preview":
				img = avatargen.RenderPreviewAt(skin, s.slim, float64(s.size))
			case "viewer":
				img = avatargen.NormalizeBackground(skin)
			default:
				return nil, errors.New("unknown render type")
			}
		}
		var buf bytes.Buffer
		if err := texture.EncodePNG(&buf, img); err != nil {
			return nil, err
		}
		p := &renderedPNG{key: key, body: buf.Bytes()}
		if !s.private {
			p.tag = fmt.Sprintf(`"%x"`, sha256.Sum256(p.body))
			d.renders.store(p)
		}
		return p, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-ch:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.(*renderedPNG), nil
	}
}

func (d *avatarDeps) writeRender(w http.ResponseWriter, r *http.Request, s renderSpec) {
	p, err := d.renderPNG(r.Context(), s)
	if err != nil && s.kind == "avatar" && s.hash != "" && r.Context().Err() == nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		s.hash = ""
		p, err = d.renderPNG(r.Context(), s)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			http.Error(w, "renderer busy", http.StatusServiceUnavailable)
			return
		}
		if s.kind == "avatar" {
			http.Error(w, "default avatar missing", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
		return
	}
	cache := previewCacheControl(s.private)
	if s.kind == "avatar" {
		cache = avatarCacheControl(s.private)
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", cache)
	if p.tag != "" {
		w.Header().Set("ETag", p.tag)
	}
	http.ServeContent(w, r, "", zeroTime(), bytes.NewReader(p.body))
}
