package main

// shell_test.go — the pieces the server-rendered pages share with the app.

import (
	"html/template"
	"strings"
	"testing"

	"skin-nexus/server/internal/ygg"
)

func renderLandingWith(t *testing.T, d landingData) string {
	t.Helper()
	if d.SiteName == "" {
		d.SiteName = "Rig Station"
	}
	d.ThemeBase = themeBaseCSS
	var sb strings.Builder
	if err := landingTmpl.Execute(&sb, landingView{
		landingData: d,
		HeadAnchors: template.HTML(landingHeadAnchors),
		BodyAnchor:  template.HTML(landingBodyAnchor),
	}); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// "My space" is the first entry for everyone, signed in or not, and its address
// is a constant: no return URL travels with it, so it cannot be bent elsewhere.
func TestMySpaceIsFirstForEveryone(t *testing.T) {
	pages := map[string]string{
		"landing, anonymous": renderLandingWith(t, landingData{Lang: "zh-CN"}),
		"landing, signed in": renderLandingWith(t, landingData{Lang: "zh-CN", LoggedIn: true}),
		"detail, anonymous":  renderTex(t, 0, false),
		"detail, signed in":  renderTex(t, 0, true),
	}
	for where, html := range pages {
		_, nav, ok := strings.Cut(html, `<nav class="topnav"`)
		if !ok {
			t.Errorf("%s: no top navigation", where)
			continue
		}
		nav, _, _ = strings.Cut(nav, "</nav>")
		_, first, _ := strings.Cut(nav, "<a ")
		if !strings.HasPrefix(first, `href="/user/dashboard">我的后台`) {
			t.Errorf("%s: the first entry is %q, want my space", where, first[:min(len(first), 60)])
		}
		if strings.Contains(nav, "upload") || strings.Contains(nav, "上传") {
			t.Errorf("%s: upload is back in the top navigation", where)
		}
	}
}

// The script has to run after every head stylesheet is known and before
// anything is painted, on each page that carries the skies.
func TestSkyBootOpensTheBody(t *testing.T) {
	for where, html := range map[string]string{
		"landing": renderLandingWith(t, landingData{Lang: "zh-CN"}),
		"detail":  renderTex(t, 0, false),
	} {
		_, body, ok := strings.Cut(html, "<body>")
		if !ok || !strings.HasPrefix(strings.TrimSpace(body), `<script data-cfasync="false">`) {
			t.Errorf("%s: the sky script is not the first thing in <body>", where)
		}
	}
}

func TestLandingCastPrefersTheLastDressedCharacter(t *testing.T) {
	players := []ygg.Player{{ID: 1, Name: "A", SkinTID: 11}, {ID: 2, Name: "B"}, {ID: 3, Name: "C", SkinTID: 13}, {ID: 4, Name: "D", SkinTID: 14}, {ID: 5, Name: "E", SkinTID: 15}}
	names := func(cast []landingFigure) string {
		var out []string
		for _, f := range cast {
			out = append(out, f.Name)
		}
		return strings.Join(out, "")
	}
	for _, tc := range []struct{ last, want string }{
		{"", "ACD"}, {"4", "DAC"}, {"2", "ACD"}, // B has nothing on
		{"999", "ACD"}, {"4 OR 1=1", "ACD"}, // somebody else's id, or junk
	} {
		if got := names(landingCast(players, tc.last)); got != tc.want {
			t.Errorf("last=%q: cast %q, want %q", tc.last, got, tc.want)
		}
	}
}

func TestLandingHeroNeverShowsBorrowedArtwork(t *testing.T) {
	cast := landingSamples([]landingTexture{{URL: "/textures/c", Flat: true}, {URL: "/preview/1"}, {URL: "/preview/2"}, {URL: "/preview/3"}, {URL: "/preview/4"}})
	if len(cast) != 3 || cast[0].URL != "/preview/1" || cast[0].Name != "" {
		t.Errorf("samples = %+v, want three unnamed skins and no cape", cast)
	}
	if html := renderLandingWith(t, landingData{Lang: "zh-CN"}); !strings.Contains(html, `<svg class="blank"`) {
		t.Error("an empty library must fall back to the plain silhouette")
	}
}
