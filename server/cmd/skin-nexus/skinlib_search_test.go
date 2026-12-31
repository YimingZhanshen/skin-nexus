package main

// End-to-end head + prerender for a `?q=` skin library request: the store gets
// the keyword, the prerendered block answers it, the canonical keeps q (and the
// locale ?hl=), unknown parameters are dropped, and the JSON-LD SearchAction
// target uses the same canonical shape.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"skin-nexus/server/internal/store"
)

func TestSkinlibSearchQueryKeptInCanonicalOnly(t *testing.T) {
	st := &fakeSkinlib{
		rows:  []store.SkinlibRow{{TID: 7, Name: "夜行者", Nickname: "steve", Type: "skin"}},
		total: 1,
	}
	h := spaFixture(t, st, nil)
	req := httptest.NewRequest(http.MethodGet, "/skinlib?q=%E5%A4%9C%E8%A1%8C%E8%80%85&utm_source=x&hl=en", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if st.opt.Keyword != "夜行者" {
		t.Fatalf("store keyword = %q, want the search term", st.opt.Keyword)
	}
	for _, want := range []string{
		`rel="canonical" href="https://skin.example.com/skinlib?q=%e5%a4%9c%e8%a1%8c%e8%80%85&amp;hl=en"`,
		`rel="alternate" hreflang="zh-CN" href="https://skin.example.com/skinlib?q=%e5%a4%9c%e8%a1%8c%e8%80%85&amp;hl=zh-CN"`,
		// encoding/json escapes "&" as \u0026 inside the ld+json block.
		`"target":"https://skin.example.com/skinlib?q={search_term_string}\u0026hl=en"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q:\n%s", want, body)
		}
	}
	head, _, _ := strings.Cut(body, "</head>")
	if strings.Contains(head, "utm_source") {
		t.Errorf("an unknown query parameter leaked into the head:\n%s", head)
	}
}
