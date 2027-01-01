package main

// SkinNexus · Copyright (C) 2026 SkinNexus contributors · AGPL-3.0

// sky.go — the four skies on server-rendered pages.
//
// theme-sky.css, shell.css and sky-boot.js are the same files the SPA consumes
// (web/src/style.css @imports the stylesheets, web/vite.config.js inlines the
// script into index.html), so a server page and the app cannot disagree about which
// sky is up or what it looks like.

import (
	"embed"
	"html/template"
)

//go:embed theme-sky.css sky-boot.js shell.css
var skyFS embed.FS

func mustSkyFile(name string) string {
	b, err := skyFS.ReadFile(name)
	if err != nil {
		panic(name + " missing from build: " + err.Error())
	}
	return string(b)
}

// themeSkyCSS layers over themeBaseCSS and only applies under [data-sky].
var themeSkyCSS = template.CSS(mustSkyFile("theme-sky.css"))

// skyBootTag must be the first element of <body>: by then every head
// stylesheet (theme pack, custom CSS) is known and nothing has been painted.
// data-cfasync="false" keeps Cloudflare's Rocket Loader from deferring it past
// the first paint, the same reason theme mode scripts carry it.
var skyBootTag = template.HTML(`<script data-cfasync="false">` + mustSkyFile("sky-boot.js") + `</script>`)
