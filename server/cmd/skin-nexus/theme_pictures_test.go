package main

// theme_pictures_test.go — a pack's landing pictures and topbar logo on the
// server-rendered pages.

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/appearance"
	"skin-nexus/server/internal/seo"
	"skin-nexus/server/internal/theme"
)

func landingWithPack(t *testing.T, manifest string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "campus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"theme.json": manifest, "day.webp": "x", "logo.png": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := theme.NewRegistry(root, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Get("campus"); err != nil {
		t.Fatal("the fixture pack did not load")
	}
	opts := &fakeOpts{kv: map[string]string{"active_theme": "campus"}}
	return renderLanding(httptest.NewRequest("GET", "/", nil), seo.NewEngine(opts, seo.Defaults{SiteName: "Rig"}),
		appearance.NewEngine(opts, reg), landingData{Lang: "en", SiteName: "Rig"})
}

func TestLandingShowsThePackPictures(t *testing.T) {
	html := landingWithPack(t, `{"id":"campus","name":"C","version":"1.1.0","inject":{},"landing_backgrounds":{"day":"day.webp"},"brand_logo":"logo.png"}`)
	for _, want := range []string{
		`:root[data-sky="day"] .scene-photo { display: block; background-image: var(--photo-veil), url("/theme-assets/campus/1.1.0/day.webp"); }`,
		`<div class="scene-photo"></div>`,
		`class="mtn-far"`, // the drawn landscape stays underneath
		`<img src="/theme-assets/campus/1.1.0/logo.png" alt="Rig" width="32" height="32" onerror="this.onerror=null;this.src='/favicon.svg'" />`,
		`<span class="brand-name">Rig</span>`,
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg" />`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("landing is missing %s", want)
		}
	}
	if strings.Contains(html, `:root[data-sky="night"] .scene-photo`) {
		t.Error("a sky without a picture got a rule")
	}
	// A theme stylesheet link is what makes sky-boot.js step aside.
	if strings.Contains(html, `href="/theme-assets/`) {
		t.Error("the pack's pictures linked a stylesheet and switched the skies off")
	}
}

func TestLandingWithoutPackPicturesIsUnchanged(t *testing.T) {
	html := landingWithPack(t, `{"id":"campus","name":"C","version":"1.1.0","inject":{},"photo_scenes":[{"name":"S","images":{"day":"day.webp"}}]}`)
	if strings.Contains(html, "scene-photo") {
		t.Error("the photo layer is in a page that has no picture")
	}
	if !strings.Contains(html, `<img src="/favicon.svg" alt="Rig" width="32" height="32" />`) {
		t.Error("the default mark is gone")
	}
}
