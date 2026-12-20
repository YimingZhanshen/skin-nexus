package main

// captcha_csp_test.go — M4: the captcha provider's origins are a per-request
// CSP extra. They must be absent (byte-for-byte shipped policy) while no
// provider is enabled, present in the right directives while one is, and
// combinable with the operator's analytics extras without disturbing
// frame-ancestors or the rest of the boundary.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"skin-nexus/server/internal/captcha"
)

func enabledCSP(provider string) cspExtras {
	ex := cspExtras{}
	if provider != captcha.ProviderNone && provider != "" {
		ex.script, ex.style, ex.connect, ex.frame = captcha.CSPOrigins(provider)
	}
	return ex
}

func TestCaptchaCSPExtrasFollowTheEnabledProvider(t *testing.T) {
	var current atomic.Pointer[cspExtras]
	off := cspExtras{}
	current.Store(&off)
	h := securityHeadersWith(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}), func(*http.Request) cspExtras { return *current.Load() },
		cspExtras{script: []string{"https://www.googletagmanager.com"}})
	get := func(p string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Header().Get("Content-Security-Policy")
	}

	// Off: only the operator's analytics source; everything captcha-related absent.
	csp := get("/")
	for _, must := range []string{
		"script-src 'self' 'unsafe-inline' https://www.googletagmanager.com;",
		"frame-src 'self' blob:;",
		"style-src 'self' 'unsafe-inline';",
		"connect-src 'self';",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, must) {
			t.Errorf("disabled policy missing %q\nfull: %s", must, csp)
		}
	}
	if strings.Contains(csp, "cloudflare") || strings.Contains(csp, "hcaptcha") || strings.Contains(csp, "recaptcha") {
		t.Errorf("disabled policy mentions a captcha origin: %s", csp)
	}

	// Turnstile: script + frame (+ connect) on challenges.cloudflare.com.
	turn := enabledCSP(captcha.ProviderTurnstile)
	current.Store(&turn)
	csp = get("/")
	for _, must := range []string{
		"script-src 'self' 'unsafe-inline' https://www.googletagmanager.com https://challenges.cloudflare.com;",
		"frame-src 'self' blob: https://challenges.cloudflare.com;",
		"connect-src 'self' https://challenges.cloudflare.com;",
		"frame-ancestors 'none'",
		"object-src 'none'",
	} {
		if !strings.Contains(csp, must) {
			t.Errorf("turnstile policy missing %q\nfull: %s", must, csp)
		}
	}
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline';") {
		t.Errorf("turnstile policy should not touch style-src: %s", csp)
	}

	// hCaptcha: apex + wildcard in script, style, connect and frame.
	hc := enabledCSP(captcha.ProviderHCaptcha)
	current.Store(&hc)
	csp = get("/")
	hcPair := "https://hcaptcha.com https://*.hcaptcha.com"
	for _, must := range []string{
		"script-src 'self' 'unsafe-inline' https://www.googletagmanager.com " + hcPair + ";",
		"style-src 'self' 'unsafe-inline' " + hcPair + ";",
		"connect-src 'self' " + hcPair + ";",
		"frame-src 'self' blob: " + hcPair + ";",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, must) {
			t.Errorf("hcaptcha policy missing %q\nfull: %s", must, csp)
		}
	}

	// reCAPTCHA: recaptcha.net + gstatic for scripts, recaptcha.net for frame.
	rc := enabledCSP(captcha.ProviderRecaptcha)
	current.Store(&rc)
	csp = get("/")
	for _, must := range []string{
		"script-src 'self' 'unsafe-inline' https://www.googletagmanager.com https://www.recaptcha.net https://www.gstatic.com;",
		"frame-src 'self' blob: https://www.recaptcha.net;",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, must) {
			t.Errorf("recaptcha policy missing %q\nfull: %s", must, csp)
		}
	}

	// Switched off again: back to the disabled shape.
	current.Store(&off)
	if csp = get("/"); strings.Contains(csp, "cloudflare") || !strings.Contains(csp, "frame-src 'self' blob:;") {
		t.Errorf("policy did not return to the disabled shape: %s", csp)
	}
}

// With no operator extras and no dynamic function, securityHeaders still emits
// the shipped policy byte for byte (nothing above may leak into the default).
func TestCaptchaExtrasDoNotTouchTheDefaultPath(t *testing.T) {
	csp, _ := servedCSP(t, "/")
	if csp != wantDefaultPageCSP {
		t.Errorf("default policy drifted:\n got %s\nwant %s", csp, wantDefaultPageCSP)
	}
	framed, _ := servedCSP(t, "/plugin-assets/demo/ui.html")
	if !strings.Contains(framed, "frame-ancestors 'self'") || !strings.Contains(framed, "frame-src 'self' blob:;") {
		t.Errorf("framed default policy drifted: %s", framed)
	}
}
