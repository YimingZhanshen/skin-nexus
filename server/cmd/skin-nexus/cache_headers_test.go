package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"skin-nexus/server/internal/seo"
)

// Crawler-facing files must be edge-cacheable: without a Cache-Control header
// Cloudflare forwards every crawler hit to this process, and /sitemap.xml
// rebuilds itself from the database each time.
func TestCrawlerAssetsSendCacheControl(t *testing.T) {
	eng := seo.NewEngine(&fakeOpts{kv: map[string]string{}}, seo.Defaults{SiteName: "Rig", BaseURL: "https://skin.test"})
	cases := map[string]func() string{
		"robots.txt": func() string {
			rec := httptest.NewRecorder()
			robotsHandler(eng).ServeHTTP(rec, httptest.NewRequest("GET", "/robots.txt", nil))
			return rec.Header().Get("Cache-Control")
		},
		"llms.txt": func() string {
			rec := httptest.NewRecorder()
			llmsHandler(eng).ServeHTTP(rec, httptest.NewRequest("GET", "/llms.txt", nil))
			return rec.Header().Get("Cache-Control")
		},
	}
	for name, run := range cases {
		cc := run()
		if !strings.Contains(cc, "max-age=") || !strings.Contains(cc, "stale-while-revalidate=") {
			t.Errorf("%s Cache-Control = %q, want public max-age + stale-while-revalidate", name, cc)
		}
	}

	// sitemapHandler needs a real store, so the header is pinned at source.
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	start := strings.Index(string(src), "func sitemapHandler")
	if start < 0 {
		t.Fatal("no sitemapHandler in main.go")
	}
	body := string(src[start:])
	if end := strings.Index(body[1:], "\nfunc "); end >= 0 {
		body = body[:end+1]
	}
	if !strings.Contains(body, `w.Header().Set("Cache-Control", "public, max-age=`) {
		t.Error("sitemapHandler lost its Cache-Control header; crawler hits will all reach the database")
	}
}
