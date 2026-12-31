package main

// SkinNexus · Copyright (C) 2026 SkinNexus contributors · AGPL-3.0

// shell.go — the topbar, sky picker and scenery shared by the server-rendered
// pages. The app draws the same bar in web/src/components/shell/TopBar.vue and
// both take their styles from shell.css, so walking from the landing page into
// the app leaves every entry where it was.
//
// "My space" is first for everyone and always the plain /user/dashboard: a
// visitor without a session is sent to the login card by the app itself, which
// resumes there afterwards. No return address travels in the URL, so there is
// nothing to redirect elsewhere.

import "html/template"

var shellCSS = template.CSS(mustSkyFile("shell.css"))

// The bar comes in two halves because each page places its own language switch
// between them (langswitch_test.go reads the anchor out of the page source).
const shellPartials = `
{{define "topbar-start"}}<header class="topbar">
    <div class="topbar-inner" data-lens>
      <a class="brand" href="/" title="{{.SiteName}}"><span class="brand-n">{{if .BrandLogo}}<img src="{{.BrandLogo}}" alt="{{.SiteName}}" width="32" height="32" onerror="this.onerror=null;this.src='/favicon.svg'" />{{else}}<img src="/favicon.svg" alt="{{.SiteName}}" width="32" height="32" />{{end}}</span><span class="brand-name">{{.SiteName}}</span></a>
      <nav class="topnav" aria-label="{{t .Lang "page.topnav"}}">
        <a href="/user/dashboard">{{t .Lang "page.userCenter"}}{{if and .LoggedIn .Unread}}<span class="unread-badge">{{.Unread}}</span>{{end}}</a>
        <a href="/skinlib">{{t .Lang "page.skinlib"}}</a>{{if .Photo}}
        <a class="opt" href="/photo">{{t .Lang "page.photo"}}</a>{{end}}
        <a class="opt" href="/help">{{t .Lang "page.help"}}</a>
      </nav>{{end}}
{{define "topbar-end"}}{{if not .LoggedIn}}<a class="topbar-act opt" href="/login">{{t .Lang "page.login"}}</a><a class="topbar-act primary opt" href="/register">{{t .Lang "page.register"}}</a>{{end}}
    </div>
  </header>{{end}}
{{define "skies"}}<div class="skies" role="group" aria-label="{{t .Lang "page.sky"}}"><button type="button" data-sky-set="auto">{{t .Lang "page.skyAuto"}}</button><button type="button" data-sky-set="day">{{t .Lang "page.skyDay"}}</button><button type="button" data-sky-set="dusk">{{t .Lang "page.skyDusk"}}</button><button type="button" data-sky-set="rain">{{t .Lang "page.skyRain"}}</button><button type="button" data-sky-set="night">{{t .Lang "page.skyNight"}}</button></div>{{end}}
{{define "scenery"}}<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1440 320" preserveAspectRatio="none">
      <path class="mtn-far" d="M0,200 L100,162 220,190 340,128 470,172 600,118 730,164 860,108 990,158 1120,124 1260,168 1360,138 1440,162 V320 H0 Z"/>
      <path class="mtn-mid" d="M0,240 L140,206 300,236 440,190 580,230 720,186 880,226 1030,196 1180,236 1320,200 1440,226 V320 H0 Z"/>
      <path class="mtn-near" d="M0,280 L160,256 330,276 520,250 700,272 900,248 1090,270 1280,250 1440,268 V320 H0 Z"/>
    </svg>{{end}}
`

// shellSkin is what every page on this shell inlines; embedding it keeps the
// three stylesheets and the first-paint script from being wired one by one.
type shellSkin struct {
	// BrandLogo is the active pack's topbar logo URL; empty keeps the N plate.
	BrandLogo string
}

func (shellSkin) SkyCSS() template.CSS   { return themeSkyCSS }
func (shellSkin) ShellCSS() template.CSS { return shellCSS }
func (shellSkin) SkyBoot() template.HTML { return skyBootTag }

// newShellTemplate parses a page with the shared pieces in scope.
func newShellTemplate(name, page string) *template.Template {
	return template.Must(template.Must(template.New(name).Funcs(tmplFuncs).Parse(shellPartials)).Parse(page))
}
