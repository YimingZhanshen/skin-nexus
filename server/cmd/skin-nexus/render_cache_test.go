package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestShutdownJoinsAbandonedRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Use channels owned by this bubble so capacity waits are observable.
		slots, admission := renderSlots, renderAdmission
		renderSlots, renderAdmission = make(chan struct{}, 1), make(chan struct{}, 2)
		defer func() { renderSlots, renderAdmission = slots, admission }()
		renderSlots <- struct{}{}
		d := &avatarDeps{}
		s := renderSpec{kind: "avatar", size: 32}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := d.renderPNG(ctx, s); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || len(renderAdmission) != 1 {
			t.Fatal("missing detached capacity wait", err)
		}
		start := time.Now()
		d.renders.work.Shutdown()
		if len(renderAdmission) != 0 || time.Since(start) != 0 {
			t.Fatal("waited for capacity timeout or returned before release")
		}
		s.size++
		if _, err := d.renderPNG(t.Context(), s); !errors.Is(err, context.Canceled) {
			t.Fatal("renderer admitted work after shutdown", err)
		}
	})
}

func TestConditionalImagesAndDeletion(t *testing.T) {
	d := newAvatarDeps(t, fakeAvatarStore{})
	hash := strings.Repeat("a", 64)
	putSkin(t, d, hash)
	preview := func(w http.ResponseWriter, r *http.Request) { d.servePreview(w, r, hash, "skin", false, false) }
	raw := textureHandler(d.ts)
	run := func(h http.HandlerFunc, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/preview/1", nil)
		r.SetPathValue("hash", hash)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	for _, handler := range []http.HandlerFunc{preview, raw} {
		first := run(handler, "")
		tag := first.Header().Get("ETag")
		if first.Code != 200 || tag == "" || first.Body.Len() == 0 {
			t.Fatalf("first: %d %q", first.Code, tag)
		}
		w := run(handler, `"other", W/`+tag)
		if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Cache-Control") == "" {
			t.Fatalf("conditional: %d %v", w.Code, w.Header())
		}
	}
	if err := d.ts.Remove(hash); err != nil {
		t.Fatal(err)
	}
	if run(preview, "*").Code != 404 || run(raw, "*").Code != 404 {
		t.Fatal("deleted source still cached")
	}
}
func TestSharedRenderIsolation(t *testing.T) {
	d := newAvatarDeps(t, fakeAvatarStore{})
	s := renderSpec{kind: "avatar", size: 100}
	var wg sync.WaitGroup
	results := make(chan *renderedPNG, 24)
	for range cap(results) {
		wg.Go(func() {
			p, err := d.renderPNG(t.Context(), s)
			if err != nil {
				t.Error(err)
				return
			}
			results <- p
		})
	}
	wg.Wait()
	close(results)
	first := <-results
	if first == nil {
		t.Fatal("no output")
	}
	for p := range results {
		if p != first {
			t.Fatal("duplicate output")
		}
	}
	s.private = true
	p, err := d.renderPNG(t.Context(), s)
	if err != nil || p == first || p.tag != "" || d.renders.lookup(p.key) != nil {
		t.Fatal("private render retained")
	}
	s.private = false
	s.threeD = true
	p, err = d.renderPNG(t.Context(), s)
	if err != nil || p.tag == first.tag {
		t.Fatal("variants collided")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = d.renderPNG(ctx, s); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestGzipNegotiationAndVary(t *testing.T) {
	for _, header := range []string{"", "gzip;q=0", "br, gzip; q=0.00", "xgzip"} {
		r := httptest.NewRequest("GET", "/assets/file.js", nil)
		r.Header.Set("Accept-Encoding", header)
		w := httptest.NewRecorder()
		gzipHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })).ServeHTTP(w, r)
		if w.Header().Get("Vary") != "Accept-Encoding" || w.Body.String() != "ok" {
			t.Fatal(header)
		}
	}
}
func BenchmarkRenderCacheHit(b *testing.B) {
	d := &avatarDeps{}
	s := renderSpec{kind: "avatar", size: 100}
	if _, err := d.renderPNG(b.Context(), s); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := d.renderPNG(b.Context(), s); err != nil {
			b.Fatal(err)
		}
	}
}
