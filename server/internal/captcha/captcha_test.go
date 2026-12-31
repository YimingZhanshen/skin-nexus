package captcha

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// swapEndpoint points one provider at a test server and restores the map entry
// when the test ends.
func swapEndpoint(t *testing.T, provider, target string) {
	t.Helper()
	old, had := Endpoints[provider]
	Endpoints[provider] = target
	t.Cleanup(func() {
		if had {
			Endpoints[provider] = old
		} else {
			delete(Endpoints, provider)
		}
	})
}

func cfgFor(provider string) Config {
	return Config{Provider: provider, SiteKey: "site-key-" + provider, Secret: "secret-" + provider}
}

func jsonServer(t *testing.T, status int, body string, seen *url.Values) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("siteverify method = %s, want POST", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q", ct)
		}
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		if seen != nil {
			*seen = form
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEnabledAndLoad(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"off", Config{Provider: ProviderNone, SiteKey: "s", Secret: "k"}, false},
		{"unknown provider", Config{Provider: "captcha-x", SiteKey: "s", Secret: "k"}, false},
		{"missing site key", Config{Provider: ProviderTurnstile, Secret: "k"}, false},
		{"missing secret", Config{Provider: ProviderTurnstile, SiteKey: "s", Secret: "  "}, false},
		{"turnstile", Config{Provider: ProviderTurnstile, SiteKey: "s", Secret: "k"}, true},
		{"hcaptcha", Config{Provider: ProviderHCaptcha, SiteKey: "s", Secret: "k"}, true},
		{"recaptcha", Config{Provider: ProviderRecaptcha, SiteKey: "s", Secret: "k"}, true},
	}
	for _, c := range cases {
		if got := Enabled(c.cfg); got != c.want {
			t.Errorf("Enabled(%s) = %v, want %v", c.name, got, c.want)
		}
	}

	if cfg := Load(func(string) (string, bool) { return "", false }); cfg.Provider != ProviderNone || cfg.SiteKey != "" || cfg.Secret != "" || cfg.Invisible {
		t.Errorf("Load with no options = %+v, want none defaults", cfg)
	}
	opts := map[string]string{
		"captcha_provider":            " ReCAPTCHA ",
		"captcha_site_key":            " site-key ",
		"captcha_secret_key":          " secret ",
		"captcha_recaptcha_invisible": "1",
	}
	cfg := Load(func(k string) (string, bool) { v, ok := opts[k]; return v, ok })
	if cfg.Provider != ProviderRecaptcha || cfg.SiteKey != "site-key" || cfg.Secret != "secret" || !cfg.Invisible {
		t.Errorf("Load = %+v", cfg)
	}
	// Invisible only means something for reCAPTCHA; other providers ignore it.
	opts["captcha_provider"] = "turnstile"
	if cfg := Load(func(k string) (string, bool) { v, ok := opts[k]; return v, ok }); cfg.Invisible {
		t.Error("Invisible must be false for providers other than reCAPTCHA")
	}
}

func TestVerifyPassAllProviders(t *testing.T) {
	for _, provider := range []string{ProviderTurnstile, ProviderHCaptcha, ProviderRecaptcha} {
		t.Run(provider, func(t *testing.T) {
			var seen url.Values
			srv := jsonServer(t, http.StatusOK, `{"success":true,"hostname":"skin.example.com"}`, &seen)
			swapEndpoint(t, provider, srv.URL)
			res, err := Verify(context.Background(), cfgFor(provider), "tok-123", "203.0.113.9", "skin.example.com")
			if err != nil {
				t.Fatalf("Verify error: %v", err)
			}
			if res.Category != OK {
				t.Fatalf("category = %q, want ok (result %+v)", res.Category, res)
			}
			if res.Hostname != "skin.example.com" {
				t.Errorf("hostname = %q", res.Hostname)
			}
			if seen.Get("secret") != "secret-"+provider || seen.Get("response") != "tok-123" {
				t.Errorf("form secret/response = %q / %q", seen.Get("secret"), seen.Get("response"))
			}
			if seen.Get("remoteip") != "203.0.113.9" {
				t.Errorf("remoteip = %q, want the parseable address", seen.Get("remoteip"))
			}
			if provider == ProviderHCaptcha {
				if seen.Get("sitekey") != "site-key-hcaptcha" {
					t.Errorf("hCaptcha must send sitekey, got %q", seen.Get("sitekey"))
				}
			} else if seen.Has("sitekey") {
				t.Errorf("%s must not send sitekey", provider)
			}
		})
	}
}

func TestRemoteIPOnlyForwardedWhenParseable(t *testing.T) {
	var seen url.Values
	srv := jsonServer(t, http.StatusOK, `{"success":true,"hostname":"skin.example.com"}`, &seen)
	swapEndpoint(t, ProviderTurnstile, srv.URL)
	for _, raw := range []string{"", "not-an-ip", "example.com", "203.0.113.9:8080"} {
		if _, err := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", raw, "skin.example.com"); err != nil {
			t.Fatal(err)
		}
		if seen.Has("remoteip") {
			t.Errorf("remoteip forwarded for %q: %q", raw, seen.Get("remoteip"))
		}
	}
	if _, err := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", "2001:db8::1", "skin.example.com"); err != nil {
		t.Fatal(err)
	}
	if seen.Get("remoteip") != "2001:db8::1" {
		t.Errorf("IPv6 remoteip = %q", seen.Get("remoteip"))
	}
}

func TestVerifyFailedToken(t *testing.T) {
	srv := jsonServer(t, http.StatusOK, `{"success":false,"error-codes":["invalid-input-response"]}`, nil)
	swapEndpoint(t, ProviderTurnstile, srv.URL)
	res, err := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", "", "skin.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if res.Category != Failed || res.ProviderCode != "invalid-input-response" {
		t.Errorf("result = %+v, want failed/invalid-input-response", res)
	}
}

func TestHostnameRules(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		received string
		expected string
		want     Category
	}{
		{"turnstile exact", ProviderTurnstile, "skin.example.com", "skin.example.com", OK},
		{"turnstile case insensitive", ProviderTurnstile, "SKIN.Example.COM", "skin.example.com", OK},
		{"turnstile mismatch", ProviderTurnstile, "other.example.com", "skin.example.com", Failed},
		{"turnstile missing hostname", ProviderTurnstile, "", "skin.example.com", Failed},
		{"turnstile trailing dot is not exact", ProviderTurnstile, "skin.example.com.", "skin.example.com", Failed},
		{"recaptcha exact", ProviderRecaptcha, "skin.example.com", "skin.example.com", OK},
		{"recaptcha parent is not accepted", ProviderRecaptcha, "example.com", "skin.example.com", Failed},
		{"hcaptcha registered domain", ProviderHCaptcha, "example.com", "skin.example.com", OK},
		{"hcaptcha apex equals site", ProviderHCaptcha, "example.com", "example.com", OK},
		{"hcaptcha not-provided", ProviderHCaptcha, "not-provided", "skin.example.com", OK},
		{"hcaptcha empty", ProviderHCaptcha, "", "skin.example.com", Failed},
		{"hcaptcha other domain", ProviderHCaptcha, "evil.example", "skin.example.com", Failed},
		{"hcaptcha suffix trap", ProviderHCaptcha, "notexample.com", "skin.example.com", Failed},
		{"hcaptcha tld is not a parent", ProviderHCaptcha, "com", "skin.example.com", Failed},
		{"hcaptcha trailing dots", ProviderHCaptcha, "example.com.", "skin.example.com.", OK},
		{"hcaptcha ip has no parent", ProviderHCaptcha, "203.0.113.9", "127.0.0.1", Failed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"success": true, "hostname": c.received})
			srv := jsonServer(t, http.StatusOK, string(body), nil)
			swapEndpoint(t, c.provider, srv.URL)
			res, err := Verify(context.Background(), cfgFor(c.provider), "tok", "", c.expected)
			if err != nil {
				t.Fatal(err)
			}
			if res.Category != c.want {
				t.Fatalf("category = %q, want %q (result %+v)", res.Category, c.want, res)
			}
			if res.Hostname != c.received {
				t.Errorf("hostname = %q, want %q", res.Hostname, c.received)
			}
		})
	}
}

func TestHostnameMismatchCarriesLocalMarker(t *testing.T) {
	srv := jsonServer(t, http.StatusOK, `{"success":true,"hostname":"other.example.com"}`, nil)
	swapEndpoint(t, ProviderRecaptcha, srv.URL)
	res, _ := Verify(context.Background(), cfgFor(ProviderRecaptcha), "tok", "", "skin.example.com")
	if res.Category != Failed || res.ProviderCode != "hostname-mismatch" || res.Hostname != "other.example.com" {
		t.Errorf("result = %+v", res)
	}
}

func TestEmptySiteHostnameSkipsHostnameCheck(t *testing.T) {
	srv := jsonServer(t, http.StatusOK, `{"success":true,"hostname":"whatever.example"}`, nil)
	swapEndpoint(t, ProviderTurnstile, srv.URL)
	res, _ := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", "", "")
	if res.Category != OK {
		t.Errorf("category = %q, want ok when no site hostname is known", res.Category)
	}
}

func TestConfigurationAndProviderErrorsAreUnavailable(t *testing.T) {
	cases := []struct {
		provider string
		body     string
		code     string
	}{
		{ProviderTurnstile, `{"success":false,"error-codes":["invalid-input-secret"]}`, "invalid-input-secret"},
		{ProviderTurnstile, `{"success":false,"error-codes":["missing-input-secret"]}`, "missing-input-secret"},
		{ProviderRecaptcha, `{"success":false,"error-codes":["invalid-input-secret"]}`, "invalid-input-secret"},
		{ProviderHCaptcha, `{"success":false,"error-codes":["sitekey-secret-mismatch"]}`, "sitekey-secret-mismatch"},
		{ProviderHCaptcha, `{"success":false,"error-codes":["not-using-dummy-passcode"]}`, "not-using-dummy-passcode"},
		{ProviderHCaptcha, `{"success":true,"error-codes":["invalid-sitekey"],"hostname":"skin.example.com"}`, "invalid-sitekey"},
		{ProviderTurnstile, `{"success":false,"error-codes":["internal-error"]}`, "internal-error"},
		{ProviderHCaptcha, `{"success":false,"error-codes":["bad-request"]}`, "bad-request"},
		{ProviderRecaptcha, `{"success":false,"error-codes":["missing-remoteip"]}`, "missing-remoteip"},
		{ProviderRecaptcha, `{"success":false,"error-codes":["invalid-remoteip"]}`, "invalid-remoteip"},
	}
	for _, c := range cases {
		t.Run(c.provider+"/"+c.code, func(t *testing.T) {
			srv := jsonServer(t, http.StatusOK, c.body, nil)
			swapEndpoint(t, c.provider, srv.URL)
			res, err := Verify(context.Background(), cfgFor(c.provider), "tok", "", "skin.example.com")
			if err != nil {
				t.Fatal(err)
			}
			if res.Category != Unavailable || res.ProviderCode != c.code {
				t.Errorf("result = %+v, want unavailable/%s", res, c.code)
			}
		})
	}
}

func TestBrokenProviderAnswersAreUnavailable(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"http 500", http.StatusInternalServerError, `{"success":true}`},
		{"http 429", http.StatusTooManyRequests, `{}`},
		{"not json", http.StatusOK, `<html>oops</html>`},
		{"null body", http.StatusOK, `null`},
		{"missing success", http.StatusOK, `{"hostname":"skin.example.com"}`},
		{"success as string", http.StatusOK, `{"success":"true","hostname":"skin.example.com"}`},
		{"success as number", http.StatusOK, `{"success":1,"hostname":"skin.example.com"}`},
		{"error-codes not array", http.StatusOK, `{"success":false,"error-codes":"invalid-input-response"}`},
		{"error-codes null", http.StatusOK, `{"success":false,"error-codes":null}`},
		{"error-codes non-string element", http.StatusOK, `{"success":false,"error-codes":[123]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := jsonServer(t, c.status, c.body, nil)
			swapEndpoint(t, ProviderTurnstile, srv.URL)
			res, err := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", "", "skin.example.com")
			if err != nil {
				t.Fatal(err)
			}
			if res.Category != Unavailable {
				t.Errorf("result = %+v, want unavailable", res)
			}
		})
	}
}

func TestNetworkTimeoutAndCancelAreUnavailable(t *testing.T) {
	// A hanging provider is bounded by the caller deadline; the same branch as
	// the package's own 10s timeout. The handler is released explicitly:
	// net/http only cancels a server request context once the connection is
	// noticed closed, which a silent handler does not.
	unblock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
	}))
	defer func() { close(unblock); srv.Close() }()
	swapEndpoint(t, ProviderTurnstile, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Verify(ctx, cfgFor(ProviderTurnstile), "tok", "", "skin.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if res.Category != Unavailable {
		t.Errorf("result = %+v, want unavailable", res)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("Verify waited %s instead of honouring the deadline", time.Since(start))
	}

	// Closed listener: network error.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	swapEndpoint(t, ProviderTurnstile, deadURL)
	if res, err := Verify(context.Background(), cfgFor(ProviderTurnstile), "tok", "", "skin.example.com"); err != nil || res.Category != Unavailable {
		t.Errorf("closed listener: result=%+v err=%v", res, err)
	}
}

func TestMissingTokenNeverCallsProvider(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	t.Cleanup(srv.Close)
	swapEndpoint(t, ProviderTurnstile, srv.URL)
	for _, token := range []string{"", "   "} {
		res, err := Verify(context.Background(), cfgFor(ProviderTurnstile), token, "", "skin.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if res.Category != Failed || res.ProviderCode != "missing-input-response" {
			t.Errorf("token %q: result = %+v", token, res)
		}
	}
	// Oversized tokens are refused before leaving the box.
	huge := strings.Repeat("x", maxTokenBytes+1)
	if res, err := Verify(context.Background(), cfgFor(ProviderTurnstile), huge, "", "skin.example.com"); err != nil || res.Category != Failed {
		t.Errorf("oversized token: result=%+v err=%v", res, err)
	}
	if calls.Load() != 0 {
		t.Errorf("siteverify called %d times for refused tokens", calls.Load())
	}
}

func TestEachProviderHitsItsOwnEndpoint(t *testing.T) {
	for _, provider := range []string{ProviderTurnstile, ProviderHCaptcha, ProviderRecaptcha} {
		if Endpoints[provider] == "" {
			t.Fatalf("no endpoint registered for %s", provider)
		}
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"hostname":"skin.example.com"}`))
		}))
		swapEndpoint(t, provider, srv.URL)
		if _, err := Verify(context.Background(), cfgFor(provider), "tok", "", "skin.example.com"); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if hits.Load() != 1 {
			t.Errorf("%s: hits = %d", provider, hits.Load())
		}
	}
}

// Production constants (transcribed from ADR-0038 / provider docs). Runs
// before any swapEndpoint cleanup has to matter; separate from the swap test
// so the map is still pristine.
func TestProductionEndpoints(t *testing.T) {
	if got := Endpoints[ProviderTurnstile]; got != "https://challenges.cloudflare.com/turnstile/v0/siteverify" {
		t.Errorf("turnstile endpoint = %q", got)
	}
	if got := Endpoints[ProviderHCaptcha]; got != "https://api.hcaptcha.com/siteverify" {
		t.Errorf("hcaptcha endpoint = %q", got)
	}
	if got := Endpoints[ProviderRecaptcha]; got != "https://www.recaptcha.net/recaptcha/api/siteverify" {
		t.Errorf("recaptcha endpoint = %q", got)
	}
}

func TestUnknownProviderIsAnError(t *testing.T) {
	res, err := Verify(context.Background(), Config{Provider: "bogus", SiteKey: "s", Secret: "k"}, "tok", "", "skin.example.com")
	if err == nil || res.Category != Unavailable {
		t.Errorf("result=%+v err=%v, want unavailable + error", res, err)
	}
}

func TestCSPOrigins(t *testing.T) {
	s, st, c, f := CSPOrigins(ProviderTurnstile)
	if strings.Join(s, " ") != "https://challenges.cloudflare.com" ||
		strings.Join(f, " ") != "https://challenges.cloudflare.com" || len(st) != 0 {
		t.Errorf("turnstile origins: script=%v style=%v connect=%v frame=%v", s, st, c, f)
	}
	s, st, c, f = CSPOrigins(ProviderHCaptcha)
	wantHC := "https://hcaptcha.com https://*.hcaptcha.com"
	for name, got := range map[string][]string{"script": s, "style": st, "connect": c, "frame": f} {
		if strings.Join(got, " ") != wantHC {
			t.Errorf("hcaptcha %s = %v, want %q", name, got, wantHC)
		}
	}
	s, st, c, f = CSPOrigins(ProviderRecaptcha)
	if strings.Join(s, " ") != "https://www.recaptcha.net https://www.gstatic.com" ||
		strings.Join(f, " ") != "https://www.recaptcha.net" ||
		strings.Join(c, " ") != "https://www.recaptcha.net" || len(st) != 0 {
		t.Errorf("recaptcha origins: script=%v style=%v connect=%v frame=%v", s, st, c, f)
	}
	if s, st, c, f := CSPOrigins(ProviderNone); s != nil || st != nil || c != nil || f != nil {
		t.Errorf("none origins must be empty: %v %v %v %v", s, st, c, f)
	}
}
