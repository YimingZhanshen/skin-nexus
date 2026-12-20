// Package captcha verifies bot-check tokens (Turnstile, hCaptcha, reCAPTCHA v2)
// against each provider's siteverify endpoint.
//
// Verification is fail-closed: a timeout, transport error, non-200 answer,
// malformed body, or a secret the provider refuses all come back as
// Unavailable, and callers answer 503 rather than letting the request through.
// The classification mirrors NextSkin ADR-0038: only a well-formed answer that
// says the token is bad is the visitor's Failed; a broken site configuration
// (missing/invalid secret, sitekey mismatch) is the operator's Unavailable and
// must not count against the visitor's rate limit or lockout.
//
// Nothing here logs: the token and secret travel only in the request body, and
// callers log the provider plus the category, never the request.
package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	ProviderNone      = "none"
	ProviderTurnstile = "turnstile"
	ProviderHCaptcha  = "hcaptcha"
	ProviderRecaptcha = "recaptcha"
)

// Config is the site's saved captcha configuration.
type Config struct {
	Provider  string
	SiteKey   string
	Secret    string
	Invisible bool
}

// Defaults are the option keys' fallbacks (captcha has no env variables).
var Defaults = map[string]string{
	"captcha_provider":            ProviderNone,
	"captcha_site_key":            "",
	"captcha_secret_key":          "",
	"captcha_recaptcha_invisible": "0",
}

// HostnameOf extracts the hostname a site URL points at, or "" when the value
// is not a URL (empty means the hostname check is skipped).
func HostnameOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// ValidProvider reports whether p is one of the accepted captcha_provider values.
func ValidProvider(p string) bool {
	switch p {
	case ProviderNone, ProviderTurnstile, ProviderHCaptcha, ProviderRecaptcha:
		return true
	}
	return false
}

// Enabled is the single on/off rule: a provider other than none AND both keys
// present. A half-filled configuration behaves exactly like off.
func Enabled(cfg Config) bool {
	p := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if p == ProviderNone || !ValidProvider(p) {
		return false
	}
	return strings.TrimSpace(cfg.SiteKey) != "" && strings.TrimSpace(cfg.Secret) != ""
}

// Load reads the four captcha option keys through get (value, found),
// falling back to Defaults for missing keys.
func Load(get func(key string) (string, bool)) Config {
	read := func(key string) string {
		if v, ok := get(key); ok {
			return strings.TrimSpace(v)
		}
		return Defaults[key]
	}
	provider := strings.ToLower(read("captcha_provider"))
	if provider == "" {
		provider = ProviderNone
	}
	return Config{
		Provider:  provider,
		SiteKey:   read("captcha_site_key"),
		Secret:    read("captcha_secret_key"),
		Invisible: provider == ProviderRecaptcha && truthy(read("captcha_recaptcha_invisible")),
	}
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// Endpoints maps each provider to its siteverify URL. A package variable (and
// exported) so handler tests in other packages can point a provider at an
// httptest server; production never changes these constants, and nothing
// request-derived ever reaches them.
var Endpoints = map[string]string{
	ProviderTurnstile: "https://challenges.cloudflare.com/turnstile/v0/siteverify",
	ProviderHCaptcha:  "https://api.hcaptcha.com/siteverify",
	ProviderRecaptcha: "https://www.recaptcha.net/recaptcha/api/siteverify",
}

const verifyTimeout = 10 * time.Second

// maxTokenBytes bounds what a client can make us forward; real provider tokens
// stay well under this (hCaptcha's JWT-like tokens are the largest).
const maxTokenBytes = 8192

var httpClient = &http.Client{Timeout: verifyTimeout}

// Category is the verification verdict class.
type Category string

const (
	OK          Category = "ok"
	Failed      Category = "failed"
	Unavailable Category = "unavailable"
)

// Result is the classified outcome. ProviderCode carries the provider's own
// error code when it sent one (for a hostname mismatch with no provider code,
// the local marker "hostname-mismatch" is used so the admin test can say why).
// Hostname is the hostname the provider reported, for operator diagnostics.
type Result struct {
	Category     Category
	ProviderCode string
	Hostname     string
}

// configurationErrors are the siteverify codes that mean the station's own
// keys are wrong, not the visitor's token (ADR-0038).
var configurationErrors = map[string]map[string]bool{
	ProviderTurnstile: {
		"missing-input-secret": true,
		"invalid-input-secret": true,
	},
	ProviderHCaptcha: {
		"missing-input-secret":     true,
		"invalid-input-secret":     true,
		"sitekey-secret-mismatch":  true,
		"missing-input-sitekey":    true,
		"invalid-input-sitekey":    true,
		"invalid-sitekey":          true,
		"not-using-dummy-passcode": true,
	},
	ProviderRecaptcha: {
		"missing-input-secret": true,
		"invalid-input-secret": true,
	},
}

// providerErrors are siteverify codes that mean the provider could not judge
// the token at all.
var providerErrors = map[string]bool{
	"internal-error":   true,
	"bad-request":      true,
	"missing-remoteip": true,
	"invalid-remoteip": true,
}

// Verify checks one token with the provider's siteverify endpoint.
//
// The returned error is reserved for an unusable configuration (unknown
// provider); every provider-side failure is classified into Result.Category
// so callers handle one decision table. siteHostname is the station's own
// hostname (from site_url); empty skips the hostname check.
func Verify(ctx context.Context, cfg Config, token, remoteIP, siteHostname string) (Result, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	endpoint, ok := Endpoints[provider]
	if !ok {
		return Result{Category: Unavailable}, fmt.Errorf("captcha: unknown provider %q", provider)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return Result{Category: Failed, ProviderCode: "missing-input-response"}, nil
	}
	if len(token) > maxTokenBytes {
		return Result{Category: Failed, ProviderCode: "invalid-input-response"}, nil
	}

	form := url.Values{}
	form.Set("secret", strings.TrimSpace(cfg.Secret))
	form.Set("response", token)
	// remoteip only when it really is an address: forwarding a hostname or
	// garbage makes some providers answer with a provider error.
	if ip := strings.TrimSpace(remoteIP); ip != "" && net.ParseIP(ip) != nil {
		form.Set("remoteip", ip)
	}
	if provider == ProviderHCaptcha {
		form.Set("sitekey", strings.TrimSpace(cfg.SiteKey))
	}

	rctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Result{Category: Unavailable}, nil
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return Result{Category: Unavailable}, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{Category: Unavailable}, nil
	}

	var data map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil || data == nil {
		return Result{Category: Unavailable}, nil
	}

	var codes []string
	if raw, has := data["error-codes"]; has {
		trimmed := bytes.TrimSpace(raw)
		// null or a non-array is not a valid answer shape (ADR-0038).
		if len(trimmed) == 0 || trimmed[0] != '[' {
			return Result{Category: Unavailable}, nil
		}
		if err := json.Unmarshal(trimmed, &codes); err != nil {
			return Result{Category: Unavailable}, nil
		}
	}
	rawSuccess, hasSuccess := data["success"]
	trimmedSuccess := bytes.TrimSpace(rawSuccess)
	if !hasSuccess || (string(trimmedSuccess) != "true" && string(trimmedSuccess) != "false") {
		first := ""
		if len(codes) > 0 {
			first = codes[0]
		}
		return Result{Category: Unavailable, ProviderCode: first}, nil
	}
	success := string(trimmedSuccess) == "true"

	host := ""
	if raw, ok := data["hostname"]; ok {
		if err := json.Unmarshal(raw, &host); err != nil {
			host = ""
		}
	}

	for _, c := range codes {
		if configurationErrors[provider][c] {
			return Result{Category: Unavailable, ProviderCode: c, Hostname: host}, nil
		}
	}
	for _, c := range codes {
		if providerErrors[c] {
			return Result{Category: Unavailable, ProviderCode: c, Hostname: host}, nil
		}
	}
	first := ""
	if len(codes) > 0 {
		first = codes[0]
	}
	if !success {
		return Result{Category: Failed, ProviderCode: first, Hostname: host}, nil
	}
	expected := strings.ToLower(strings.TrimSpace(siteHostname))
	if expected == "" {
		return Result{Category: OK, ProviderCode: first, Hostname: host}, nil
	}
	if hostnameMatches(provider, host, expected) {
		return Result{Category: OK, ProviderCode: first, Hostname: host}, nil
	}
	code := first
	if code == "" {
		code = "hostname-mismatch"
	}
	return Result{Category: Failed, ProviderCode: code, Hostname: host}, nil
}

// hostnameMatches mirrors ADR-0038: every provider must report the station's
// own hostname; hCaptcha reports the registered domain (or "not-provided"
// under load, and its docs say the field is browser-derived), so its parent
// domain is accepted too. Trailing root dots are ignored; a top-level domain
// is not a parent, and an IP site has no parent.
func hostnameMatches(provider, received, expected string) bool {
	host := strings.ToLower(received)
	if host == expected {
		return true
	}
	if provider != ProviderHCaptcha || host == "" {
		return false
	}
	if host == "not-provided" {
		return true
	}
	site := strings.TrimSuffix(expected, ".")
	parent := strings.TrimSuffix(host, ".")
	if isIPLiteral(site) || !strings.Contains(parent, ".") {
		return false
	}
	return site == parent || strings.HasSuffix(site, "."+parent)
}

func isIPLiteral(s string) bool {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	return net.ParseIP(s) != nil
}

// CSPOrigins returns the extra sources the page's Content-Security-Policy
// needs while this provider is active. Turnstile and reCAPTCHA load their
// script from one origin and frame from one origin; hCaptcha's docs ask for
// the apex plus wildcard for script, frame, connect and style (asset
// subdomains vary, so specific hosts must not be hard-coded).
func CSPOrigins(provider string) (script, style, connect, frame []string) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderTurnstile:
		return []string{"https://challenges.cloudflare.com"}, nil,
			[]string{"https://challenges.cloudflare.com"},
			[]string{"https://challenges.cloudflare.com"}
	case ProviderHCaptcha:
		hc := func() []string { return []string{"https://hcaptcha.com", "https://*.hcaptcha.com"} }
		return hc(), hc(), hc(), hc()
	case ProviderRecaptcha:
		return []string{"https://www.recaptcha.net", "https://www.gstatic.com"}, nil,
			[]string{"https://www.recaptcha.net"},
			[]string{"https://www.recaptcha.net"}
	}
	return nil, nil, nil, nil
}
