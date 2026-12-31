package main

import (
	"strings"
	"testing"
)

func TestDeletedSourceReleasesOnlyItsCachedRender(t *testing.T) {
	d := newAvatarDeps(t, fakeAvatarStore{})
	s := renderSpec{kind: "avatar", hash: strings.Repeat("b", 64), size: 100}
	putSkin(t, d, s.hash)
	old, err := d.renderPNG(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if d.renders.lookup(old.key) != old {
		t.Fatal("render was not cached")
	}
	if err := d.ts.Remove(s.hash); err != nil {
		t.Fatal(err)
	}
	if _, err := d.renderPNG(t.Context(), s); err == nil {
		t.Fatal("missing source served")
	}
	if len(d.renders.entries) != 0 || d.renders.recent.Len() != 0 {
		t.Fatal("stale entry retained")
	}

	// Simulate a second lookup finishing its file check after replacement.
	newer := &renderedPNG{key: old.key}
	d.renders.store(newer)
	if _, err := d.existingRender(s.hash, old); err == nil {
		t.Fatal("expected a failed source check")
	}
	if d.renders.lookup(old.key) != newer || d.renders.recent.Len() != 1 {
		t.Fatal("late failure removed replacement")
	}
}
