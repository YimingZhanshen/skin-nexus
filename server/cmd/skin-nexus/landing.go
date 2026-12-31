package main

// SkinNexus · Copyright (C) 2026 SkinNexus contributors · AGPL-3.0

// landing.go: the public, server-rendered landing page served at "/".
//
// Rationale (2026-10-25 拍板): the SPA login card is fine for returning players
// but a dead end for first-time visitors, crawlers and AI agents. The landing
// page is rendered by Go templates straight into the response body — readable
// without JavaScript — and reuses the SEO + appearance injection layers so the
// theme / custom CSS apply (the page consumes the same design tokens as the
// app, with fallbacks).

import (
	"embed"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/appearance"
	"skin-nexus/server/internal/avatargen"
	"skin-nexus/server/internal/seo"
	"skin-nexus/server/internal/theme"
	"skin-nexus/server/internal/webi18n"
	"skin-nexus/server/internal/ygg"
)

//go:embed theme-base.css
var themeBaseFS embed.FS

// seoCopyFor resolves the sentences the head falls back to when the operator
// left the SEO title or description empty, in the language being served. seo
// sits below webi18n and must not import it, so the injection lives here; the
// alternative is an English site whose <title> and description stay Chinese
// forever precisely because nobody wrote them. An unknown or empty language
// falls back to zh-CN inside webi18n.T, which is what the locale-blind pages
// already serve.
func seoCopyFor(lang string) seo.SiteCopy {
	return seo.SiteCopy{
		TitleDescriptor:     webi18n.T(lang, "seo.siteTitleDescriptor"),
		DescriptionWithSite: webi18n.T(lang, "seo.siteDescriptionWithSite"),
		Description:         webi18n.T(lang, "seo.siteDescription"),
	}
}

// themeBaseCSS carries the single source of truth for design tokens
// (same file web/src/style.css @imports). SSR pages inject it before
// <!--skin-theme--> so theme packs keep overriding the contract keys.
var themeBaseCSS = template.CSS(func() string {
	b, err := themeBaseFS.ReadFile("theme-base.css")
	if err != nil {
		panic("theme-base.css missing from build: " + err.Error())
	}
	return string(b)
}())

// landingTexture is one featured library card. URL follows the skinlib UI
// rule (SkinlibPage.vue): skins get the server-rendered body preview, capes
// get the flat texture image (/preview of a cape through the body renderer
// is garbage, hence 404 there).
type landingTexture struct {
	TID  int64
	Name string
	URL  string
	// Flat marks a cape: its image is the unfolded sheet, not a rendered figure.
	Flat bool
}

// landingFigure is one figure standing in the hero: the visitor's own characters
// when signed in, otherwise samples from the featured library. Name is only set
// for a character — a sample is not somebody standing there.
type landingFigure struct {
	Name string
	URL  string
}

// landingData feeds the landing template.
type landingData struct {
	Lang       string // resolved per request: "zh-CN" | "en"
	SiteName   string
	SiteURL    string
	Intro      string
	Users      int
	Players    int
	Textures   int
	Featured   []landingTexture
	Cast       []landingFigure
	Year       int
	FooterHTML template.HTML
	ThemeBase  template.CSS
	// LoggedIn: 已登录访客不再展示登录/注册 CTA（2026-10-27 逻辑修复）
	LoggedIn bool
	// Photo: 场景合影开着时顶栏多一项（同 SPA 顶栏）
	Photo bool
	// Unread: 站内通知未读数，SSR 与 SPA 同一来源（2026-11-02）
	Unread int
	// LangSwitch: 可见的中·EN 对照链接，由 renderLanding 从请求算出，
	// 调用点无法漏填（2026-11-07 D7/S2）
	LangSwitch template.HTML
}

var landingTmpl = newShellTemplate("landing", `<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<link rel="icon" type="image/svg+xml" href="/favicon.svg" />
<link rel="icon" type="image/x-icon" href="/favicon.ico" sizes="48x48" />
<link rel="apple-touch-icon" href="/apple-touch-icon.png" />
<link rel="manifest" href="/manifest.webmanifest" />
<meta name="theme-color" content="#101825" />
{{.HeadAnchors}}
<style>
  /* 落地页：天色铺满首屏，人物站在地上，左边是站名和唯一一个主按钮。令牌与外壳样式
     和应用同源（theme-base / theme-sky / shell）；主题包与自定义 CSS 在其后注入，
     仍可整体覆盖（theme-spec §注入顺序）。 */
  * { box-sizing: border-box; }
  {{.ThemeBase}}
  {{.SkyCSS}}
  {{.ShellCSS}}
  html { -webkit-text-size-adjust: 100%; scrollbar-gutter: stable; }
  body { margin: 0; min-height: 100vh; display: flex; flex-direction: column;
         font-family: var(--font-sans);
         font-size: var(--fs-m); line-height: 1.7; -webkit-font-smoothing: antialiased; line-break: strict;
         background: var(--ink); color: var(--moon); }
  ::selection { background: var(--sel); }
  :focus-visible { outline: 2px solid var(--jade); outline-offset: 2px; }
  a { color: var(--jade); }
  .skip-link { position: absolute; left: -9999px; top: 8px; z-index: var(--z-modal); padding: 8px 16px;
               border-radius: var(--r-s); background: var(--panel); color: var(--text); }
  .skip-link:focus { left: 12px; }
  /* 首屏 */
  .hero { position: relative; flex: none; margin-top: calc(var(--topbar-h) * -1); padding-top: var(--topbar-h);
          height: min(100svh, 820px); min-height: 600px; overflow: hidden; }
  .hero-in { position: relative; z-index: 1; display: flex; align-items: stretch; justify-content: space-between; gap: 32px;
             width: 100%; max-width: var(--shell-w); height: 100%; margin: 0 auto; padding: 0 32px; }
  .say { flex: 0 1 560px; min-width: 0; align-self: center; padding-bottom: 88px; }
  .hero h1 { margin: 0 0 16px; font-size: 48px; font-weight: 700; line-height: 1.25; overflow-wrap: anywhere; }
  .hero .tag { margin: 0 0 24px; max-width: 26em; font-size: var(--fs-l); line-height: 1.6; }
  .cta { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin: 0 0 32px; }
  .cta a { display: inline-block; padding: 12px 20px; border-radius: var(--r-m); corner-shape: squircle;
           font-size: var(--fs-m); line-height: 24px; text-decoration: none; font-weight: 600;
           transition: background var(--t-fast) var(--ease); }
  .cta .primary { background: var(--cinnabar); background-image: var(--btn-sheen); color: var(--on-cinnabar); padding: 12px 32px; }
  .cta .primary:hover { background-color: var(--cinnabar-hi); }
  /* 一主一静默：次动作是文字链，垫一层玻璃只为在天空上看得清 */
  .cta .alt { background: var(--glass-solid); color: var(--jade); }
  .cta .alt:hover { color: var(--jade-hi); text-decoration: underline; }
  /* 人物站在地面线上，离镜头近的在前面 */
  .cast { flex: none; align-self: flex-end; display: flex; align-items: flex-end; gap: 8px; padding-bottom: 48px; }
  .cast figure { margin: 0; display: grid; justify-items: center; gap: 8px; }
  .cast .fig { --fh: min(56svh, 460px); }
  .cast figure + figure .fig { --fh: min(48svh, 392px); }
  .cast .nameplate { max-width: 184px; }
  .cast figure:only-child { margin-right: 120px; }
  .blank { width: calc(min(56svh, 460px) * .5); height: min(56svh, 460px); fill: var(--glass-solid); }
  /* 正文 */
  .wrap { position: relative; flex: 1 0 auto; width: 100%; max-width: var(--shell-w); margin: 0 auto; padding: 32px 32px 48px; }
  .feat-head { display: flex; align-items: baseline; justify-content: space-between; gap: 16px; margin: 0 0 16px; }
  .feat h2 { margin: 0; font-size: var(--fs-xl); font-weight: 700; }
  .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(144px, 1fr)); gap: 12px; }
  .grid figure { margin: 0; border-radius: var(--r-m); corner-shape: squircle; overflow: hidden; text-align: center;
                 background: var(--panel); border: 1px solid var(--line); box-shadow: var(--shadow); }
  .grid figure:hover { border-color: var(--line-strong); }
  .grid a { display: block; padding: 16px 12px 12px; color: inherit; text-decoration: none; }
  .grid .fig { --fh: 160px; margin: 0 auto; }
  /* 精选卡标题：单行截断。ellipsis 只在元素自身宽度受限时才生效——主题包把
     .grid figure 改成居中 flex 列后，nowrap 标题的 min-content 就是整行宽度，
     实测 379px 压在 222px 卡片上、左右各盖住邻卡（azure-glass，2026-11-12 站方截图）。
     max-width: 100% 把标题限回卡片内容宽，截断才成立，全名交给 title。 */
  .grid figcaption { max-width: 100%; font-size: var(--fs-s); color: var(--moon-2); margin-top: 8px;
                     overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .more a { font-size: var(--fs-s); font-weight: 600; text-decoration: none; white-space: nowrap; }
  .more a:hover { text-decoration: underline; }
  .stats { display: flex; flex-wrap: wrap; gap: 8px 48px; margin: 48px 0 0; padding: 24px 0; border-top: 1px solid var(--line); }
  .stats div { display: flex; align-items: baseline; gap: 8px; }
  .stats b { font-size: var(--fs-2xl); font-weight: 700; line-height: 40px; font-variant-numeric: tabular-nums; }
  .stats span { font-size: var(--fs-s); color: var(--moon-2); }
  .intro { max-width: 48em; line-height: 1.8; color: var(--moon-2); }
  .intro p { margin: 0 0 8px; }
  footer.site-footer { position: relative; flex: none; padding: 16px 24px 24px;
           text-align: center; font-size: var(--fs-xs); color: var(--muted); border-top: 1px solid var(--line); }
  footer.site-footer a { color: var(--jade); text-decoration: none; }
  footer.site-footer a:hover { color: var(--jade-hi); text-decoration: underline; }
  .site-footer-links { display: flex; flex-wrap: wrap; justify-content: center; gap: 8px 16px; margin: 0 0 8px; }
  .site-footer-text { margin: 0 0 8px; white-space: pre-line; }
  .site-footer-credit { margin: 0; }
  @media (max-width: 1023px) {
    .cast figure:nth-child(n+3) { display: none; }
  }
  @media (max-width: 760px) {
    .hero { height: auto; min-height: 640px; }
    .hero-in { flex-direction: column; gap: 16px; padding: 0 16px; }
    .say { flex: none; align-self: stretch; padding: 24px 0 0; }
    .hero h1 { margin-bottom: 8px; font-size: 32px; }
    .hero .tag { margin-bottom: 16px; font-size: var(--fs-m); }
    .cta { margin-bottom: 16px; }
    .cast { align-self: center; gap: 4px; padding-bottom: 24px; }
    .cast .fig { --fh: 300px; }
    .cast figure + figure .fig { --fh: 260px; }
    .cast .nameplate { max-width: 144px; }
    .cast figure:only-child { margin-right: 0; }
    .blank { width: 150px; height: 300px; }
    .wrap { padding: 24px 16px 32px; }
    .grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
    .stats { margin-top: 32px; gap: 8px 24px; }
  }
  @media (prefers-reduced-motion: reduce) { * { animation: none !important; transition: none !important; } }
  {{.PhotoCSS}}
</style>
</head>
<body>
  {{.SkyBoot}}
  <a class="skip-link" href="#main-content">{{t .Lang "page.skip"}}</a>
  {{template "topbar-start" .}}
      {{.LangSwitch}}
      {{template "topbar-end" .}}
  <header class="hero">
    <div class="scene sky-scene" aria-hidden="true">{{template "scenery" .}}{{if .PhotoCSS}}<div class="scene-photo"></div>{{end}}</div>
    <div class="hero-in">
      <div class="say">
        <h1>{{.SiteName}}</h1>
        <p class="tag">{{t .Lang "landing.tag"}}</p>
        <div class="cta">
          {{if .LoggedIn}}<a class="primary" href="/user/dashboard">{{t .Lang "landing.enterUserCenter"}}</a>
          <a class="alt" href="/skinlib">{{t .Lang "landing.browseSkinlib"}}</a>{{else}}<a class="primary" href="/login">{{t .Lang "page.login"}}</a>
          <a class="alt" href="/register">{{t .Lang "landing.registerAccount"}}</a>{{end}}
        </div>
        {{template "skies" .}}
      </div>
      <div class="cast"{{if not .Cast}} aria-hidden="true"{{end}}>
        {{range .Cast}}<figure>{{if .Name}}<figcaption class="nameplate">{{.Name}}</figcaption>{{end}}<span class="fig"><img src="{{.URL}}" alt="{{if .Name}}{{f $.Lang "landing.castAlt" "name" .Name}}{{end}}" decoding="async" /></span></figure>
        {{else}}<svg class="blank" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 32"><path d="M4 0h8v8h4v12h-4v12H4V20H0V8h4z"/></svg>{{end}}
      </div>
    </div>
  </header>
  <main class="wrap" id="main-content" tabindex="-1">
    {{if .Featured}}
    <section class="feat">
      <div class="feat-head"><h2>{{t .Lang "landing.featured"}}</h2><p class="more"><a href="/skinlib">{{t .Lang "landing.enterSkinlib"}}</a></p></div>
      <div class="grid">
        {{range .Featured}}
        <figure><a href="/skinlib/{{.TID}}"><span class="fig{{if .Flat}} flat{{end}}"><img src="{{.URL}}" alt="{{.Name}}" loading="lazy" decoding="async" /></span><figcaption title="{{.Name}}">{{.Name}}</figcaption></a></figure>
        {{end}}
      </div>
    </section>
    {{end}}
    <section class="stats">
      <div><b>{{.Users}}</b><span>{{t .Lang "landing.statUsers"}}</span></div>
      <div><b>{{.Players}}</b><span>{{t .Lang "landing.statPlayers"}}</span></div>
      <div><b>{{.Textures}}</b><span>{{t .Lang "landing.statTextures"}}</span></div>
    </section>
    <section class="intro"><p>{{.Intro}}</p></section>
    <!-- The software datasheet that used to sit here (auth surfaces, database
         engines, the blessing importer, signature-checked packs, anonymous
         reading) was taken off the front door on 2026-11-12: players picking a
         skin and owners scanning for a register button do not read it. It is
         documented in docs/compat-matrix.md, docs/deploy.md, docs/migration.md
         and docs/theme-spec.md instead. landing_scope_test.go keeps it out. -->
    <!-- The most common first question is "why is my skin not showing"; the
         answer page is public, so the way to it is on the public front door. -->
    <p class="more"><a href="/help">{{t .Lang "landing.help"}}</a></p>
  </main>
  {{if .FooterHTML}}<footer class="site-footer">{{.FooterHTML}}</footer>{{end}}
  {{.BodyAnchor}}
</body>
</html>
`)

// pageMetaFor: SPA 壳统一 noindex（2026-10-27 逻辑修复：删除 /profile/{name}
// 假内容页 SEO 残留 —— SPA 根本没有该路由，壳是登录墙/工具页，不该进索引；
// 真内容页（landing/详情页/皮肤库）由各自渲染层自带 meta）。
func pageMetaFor(p string) seo.PageMeta {
	return seo.PageMeta{NoIndex: true}
}

// Injection anchors are passed as trusted template.HTML data: html/template
// strips HTML comments written in template source, which silently deleted the
// <!--skin-*--> markers and left the SEO/theme/custom blocks unanchored
// (2026-10-25 production regression, reproduced in tests).
const (
	landingHeadAnchors = "<!--skin-seo-->\n<!--skin-theme-->\n<!--skin-custom-head-->"
	landingBodyAnchor  = "<!--skin-custom-body-->"
)

type landingView struct {
	shellSkin
	landingData
	HeadAnchors template.HTML
	BodyAnchor  template.HTML
	// PhotoCSS shows the active pack's landing pictures; empty keeps the drawn
	// landscape and leaves the photo layer out of the page.
	PhotoCSS template.CSS
}

// landingPhotoCSS picks the picture by data-sky. Without the sky script, or
// under a sky that has no picture, no rule matches and the drawn landscape
// stays; it also stays underneath, so a picture that fails to load reveals it.
// Only the matching rule's picture is ever downloaded.
//
// The veil is --bg at fixed strengths: 68% behind the copy, 32% everywhere for
// the glass topbar. scripts/check-sky-contrast.mjs reads both numbers and
// proves 4.5:1 against a pure black and a pure white picture, so no pack can
// make the hero unreadable. The copy ends at 592px from the shell's left edge;
// the veil starts to fade there. On one column it covers the whole width.
//
// urls comes from theme.LandingBackgrounds: file names are whitelisted and the
// version is path-escaped, so nothing here can close the url() or the <style>.
func landingPhotoCSS(urls map[string]string) template.CSS {
	var rules strings.Builder
	for _, sky := range theme.LandingSkies {
		if u := urls[sky]; u != "" {
			rules.WriteString(`:root[data-sky="` + sky + `"] .scene-photo { display: block; background-image: var(--photo-veil), url("` + u + `"); }` + "\n")
		}
	}
	if rules.Len() == 0 {
		return ""
	}
	return template.CSS(`.scene-photo { display: none; position: absolute; inset: 0; z-index: 1;
    --veil-copy: color-mix(in srgb, var(--bg) 68%, transparent); --veil-rest: color-mix(in srgb, var(--bg) 32%, transparent);
    --photo-veil: linear-gradient(90deg, var(--veil-copy) max(592px, 50% - var(--shell-w) / 2 + 592px), var(--veil-rest) calc(max(592px, 50% - var(--shell-w) / 2 + 592px) + 240px));
    background-position: center bottom; background-size: cover; background-repeat: no-repeat; }
  @media (max-width: 760px) { .scene-photo { --photo-veil: linear-gradient(var(--veil-copy), var(--veil-copy)); } }
` + rules.String())
}

// renderLanding renders the landing page through the same SEO + appearance
// injection layers as the SPA shell. It takes the request, not a context, for
// one reason: the language switch can only be derived from the URL, and a
// render path that receives the request cannot forget to emit it.
func renderLanding(r *http.Request, seoEng *seo.Engine, appearEng *appearance.Engine, d landingData) string {
	ctx := r.Context()
	// A missing language means a call site forgot to resolve one, not that the
	// reader wants zh-CN — fall back loudly in the code, quietly in the page.
	if d.Lang == "" {
		d.Lang = webi18n.ResolveLang(r)
	}
	d.LangSwitch = langSwitchFor(r, d.Lang)
	d.Year = time.Now().Year()
	d.FooterHTML = appearEng.FooterData(ctx, d.SiteName, d.SiteURL, d.Year).HTML()
	intro := webi18n.T(d.Lang, "landing.intro")
	d.Intro = intro
	if d.ThemeBase == "" {
		d.ThemeBase = themeBaseCSS
	}
	var sb strings.Builder
	v := landingView{
		shellSkin:   shellSkin{BrandLogo: appearEng.BrandLogo(ctx)},
		PhotoCSS:    landingPhotoCSS(appearEng.LandingBackgrounds(ctx)),
		landingData: d,
		HeadAnchors: template.HTML(landingHeadAnchors),
		BodyAnchor:  template.HTML(landingBodyAnchor),
	}
	if err := landingTmpl.Execute(&sb, v); err != nil {
		return "<!DOCTYPE html><html><body><h1>landing render error</h1></body></html>"
	}
	html := seoEng.RenderHeadWith(ctx, sb.String(), seo.PageMeta{Description: intro, Lang: d.Lang, Copy: seoCopyFor(d.Lang)})
	return appearEng.Render(ctx, html)
}

// landingCast puts the signed-in visitor's own characters on the hero, the one
// they dressed last first. `last` comes from a cookie the fitting room writes;
// it can only reorder characters this account already owns. A character without
// a skin has nothing to draw and is left out.
func landingCast(players []ygg.Player, last string) []landingFigure {
	var cast []landingFigure
	for _, p := range players {
		if p.SkinTID == 0 {
			continue
		}
		fig := landingFigure{Name: p.Name, URL: "/preview/" + strconv.FormatInt(p.SkinTID, 10) + "?v=" + avatargen.RenderVersion}
		if last != "" && strconv.FormatInt(p.ID, 10) == last {
			cast = append([]landingFigure{fig}, cast...)
		} else {
			cast = append(cast, fig)
		}
	}
	if len(cast) > 3 {
		cast = cast[:3]
	}
	return cast
}

// landingSamples stands in for them: up to three featured skins from this
// site's own library. An empty library leaves the plain silhouette, so no
// third-party artwork ships with the software.
func landingSamples(featured []landingTexture) []landingFigure {
	var cast []landingFigure
	for _, f := range featured {
		if !f.Flat && len(cast) < 3 {
			cast = append(cast, landingFigure{URL: f.URL})
		}
	}
	return cast
}
