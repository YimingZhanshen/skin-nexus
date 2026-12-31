package seo

// The skin library answers `?q=` on the server, and RenderHeadWith gives every
// language-addressable page a self-canonical `?hl=` URL. Those two rules used
// to disagree: a search URL canonicalised to the unfiltered list, while the
// JSON-LD SearchAction still pointed at a bare `?q=` URL that canonicalises
// elsewhere. These tests pin the agreement: the canonical keeps the whitelisted
// q, the hreflang targets keep it, and substituting a term into the
// SearchAction target yields exactly the canonical URL.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func searchActionTarget(t *testing.T, html string) string {
	t.Helper()
	const open = `<script type="application/ld+json">`
	i := strings.Index(html, open)
	if i < 0 {
		t.Fatalf("no JSON-LD block in head:\n%s", html)
	}
	rest := html[i+len(open):]
	j := strings.Index(rest, `</script>`)
	if j < 0 {
		t.Fatalf("unterminated JSON-LD block:\n%s", html)
	}
	var doc struct {
		Graph []struct {
			Type            string `json:"@type"`
			PotentialAction struct {
				Type   string `json:"@type"`
				Target string `json:"target"`
			} `json:"potentialAction"`
		} `json:"@graph"`
	}
	raw := strings.ReplaceAll(rest[:j], `<\/`, `</`)
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("JSON-LD does not parse: %v\n%s", err, raw)
	}
	for _, node := range doc.Graph {
		if node.Type == "WebSite" {
			if node.PotentialAction.Type != "SearchAction" {
				t.Fatalf("WebSite.potentialAction type = %q, want SearchAction", node.PotentialAction.Type)
			}
			return node.PotentialAction.Target
		}
	}
	t.Fatalf("no WebSite node in JSON-LD: %s", raw)
	return ""
}

func TestSearchPageCanonicalMatchesSearchAction(t *testing.T) {
	e := localeEngine()
	for _, tc := range []struct {
		name      string
		lang      string
		term      string
		canonical string
		target    string
	}{
		{
			name: "english", lang: "en", term: "cats",
			canonical: "https://skin.test/skinlib?q=cats&hl=en",
			target:    "https://skin.test/skinlib?q={search_term_string}&hl=en",
		},
		{
			name: "chinese", lang: "zh-CN", term: "cats",
			canonical: "https://skin.test/skinlib?q=cats&hl=zh-CN",
			target:    "https://skin.test/skinlib?q={search_term_string}&hl=zh-CN",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := e.RenderHeadWith(context.Background(), "<!--skin-seo-->", PageMeta{
				Path: "/skinlib", Query: "q=" + tc.term, Lang: tc.lang,
			})
			amp := strings.ReplaceAll(tc.canonical, "&", "&amp;")
			if !strings.Contains(html, `rel="canonical" href="`+amp+`"`) {
				t.Errorf("canonical lost the search term or locale; want %q:\n%s", tc.canonical, html)
			}
			// Every hreflang target is a canonical URL for itself, so each one
			// carries the same whitelisted q.
			for _, want := range []string{
				`rel="alternate" hreflang="` + tc.lang + `" href="` + amp + `"`,
				`rel="alternate" hreflang="x-default" href="https://skin.test/skinlib?q=cats&amp;hl=zh-CN"`,
			} {
				if !strings.Contains(html, want) {
					t.Errorf("missing %q:\n%s", want, html)
				}
			}
			target := searchActionTarget(t, html)
			if target != tc.target {
				t.Fatalf("SearchAction target = %q, want %q", target, tc.target)
			}
			substituted := strings.ReplaceAll(target, "{search_term_string}", tc.term)
			if substituted != tc.canonical {
				t.Errorf("substituting a term into the SearchAction target lands on %q, but that page canonicalises to %q", substituted, tc.canonical)
			}
		})
	}
}

// The unfiltered list has no q to keep: its canonical and target stay the
// locale forms both sides already shipped.
func TestListCanonicalWithoutQueryKeepsLocaleTarget(t *testing.T) {
	e := localeEngine()
	html := e.RenderHeadWith(context.Background(), "<!--skin-seo-->", PageMeta{
		Path: "/skinlib", Lang: "zh-CN",
	})
	if !strings.Contains(html, `rel="canonical" href="https://skin.test/skinlib?hl=zh-CN"`) {
		t.Errorf("canonical changed for the unfiltered list:\n%s", html)
	}
	if got, want := searchActionTarget(t, html), "https://skin.test/skinlib?q={search_term_string}&hl=zh-CN"; got != want {
		t.Errorf("SearchAction target = %q, want %q", got, want)
	}
}
