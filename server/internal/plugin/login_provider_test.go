package plugin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateLoginManifest(t *testing.T) {
	base := Manifest{
		Name: "sso-test", Version: "1.0.0", HookAPI: 2, Entrypoint: "index.js",
		Permissions: []string{PermLoginProvider},
		Login:       &LoginSpec{Providers: []LoginProviderSpec{{ID: "acme", Label: "Acme SSO"}}},
	}
	if err := validateV2Manifest(&base, "."); err != nil {
		t.Fatalf("good login manifest: %v", err)
	}

	noPerm := base
	noPerm.Permissions = []string{"textures:read"}
	if err := validateV2Manifest(&noPerm, "."); err == nil {
		t.Fatal("login block without login:provider permission should fail")
	}

	permOnly := base
	permOnly.Login = nil
	if err := validateV2Manifest(&permOnly, "."); err == nil {
		t.Fatal("login:provider permission without login block should fail")
	}

	empty := base
	empty.Login = &LoginSpec{}
	if err := validateV2Manifest(&empty, "."); err == nil {
		t.Fatal("empty providers list should fail")
	}

	tooMany := base
	tooMany.Login = &LoginSpec{}
	for i := 0; i < 9; i++ {
		tooMany.Login.Providers = append(tooMany.Login.Providers, LoginProviderSpec{
			ID: "p" + string(rune('a'+i)), Label: "P",
		})
	}
	if err := validateV2Manifest(&tooMany, "."); err == nil {
		t.Fatal("more than 8 providers should fail")
	}

	for _, tc := range []struct {
		name string
		p    LoginProviderSpec
	}{
		{"uppercase id", LoginProviderSpec{ID: "Acme", Label: "Acme"}},
		{"leading dash", LoginProviderSpec{ID: "-acme", Label: "Acme"}},
		{"too long id", LoginProviderSpec{ID: strings.Repeat("a", 33), Label: "Acme"}},
		{"empty label", LoginProviderSpec{ID: "acme", Label: "   "}},
		{"long label", LoginProviderSpec{ID: "acme", Label: strings.Repeat("徽", 33)}},
	} {
		m := base
		m.Login = &LoginSpec{Providers: []LoginProviderSpec{tc.p}}
		if err := validateV2Manifest(&m, "."); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}

	dup := base
	dup.Login = &LoginSpec{Providers: []LoginProviderSpec{
		{ID: "acme", Label: "Acme"}, {ID: "acme", Label: "Acme 2"},
	}}
	if err := validateV2Manifest(&dup, "."); err == nil {
		t.Fatal("duplicate provider id should fail")
	}
}

const loginProviderManifest = `{
  "name": "sso",
  "version": "1.0.0",
  "hookApi": 2,
  "entrypoint": "index.js",
  "permissions": ["login:provider", "net:http"],
  "login": {"providers": [{"id": "acme", "label": "Acme SSO"}]},
  "net": {"http": {"hosts": ["idp.example.com"], "maxBytes": 4096, "timeoutMS": 1000}}
}`

const loginProviderScript = `
skin.login.provider("acme", {
  authorize: function (input) {
    return "https://idp.example.com/authorize?state=" + encodeURIComponent(input.state) +
      "&cc=" + encodeURIComponent(input.codeChallenge) +
      "&m=" + encodeURIComponent(input.codeChallengeMethod) +
      "&r=" + encodeURIComponent(input.redirectUri) +
      "&i=" + encodeURIComponent(input.intent);
  },
  exchange: function (input) {
    return { subject: "sub-" + input.code, email: "user@example.com", emailVerified: true,
      displayName: "Sso User", sawVerifier: input.codeVerifier, sawState: input.state,
      sawRedirect: input.redirectUri };
  }
});
`

func newProviderHost(t *testing.T, manifest, script string) *Manager {
	t.Helper()
	root := putPlugin(t, "sso", manifest, script)
	m := newTestHost(t, root)
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLoginProviderLifecycle(t *testing.T) {
	m := newProviderHost(t, loginProviderManifest, loginProviderScript)
	ctx := context.Background()

	// Disabled by default: hidden and uncallable.
	if got := m.ExternalProviders(); len(got) != 0 {
		t.Fatalf("disabled plugin exposed providers: %+v", got)
	}
	if _, err := m.CallExternalAuthorize(ctx, "sso", "acme", map[string]any{"state": "s"}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("disabled authorize err = %v", err)
	}

	if err := m.Enable(ctx, "sso"); err != nil {
		t.Fatal(err)
	}
	providers := m.ExternalProviders()
	if len(providers) != 1 || providers[0] != (ExternalProvider{Plugin: "sso", Provider: "acme", Label: "Acme SSO"}) {
		t.Fatalf("providers = %+v", providers)
	}

	url, err := m.CallExternalAuthorize(ctx, "sso", "acme", map[string]any{
		"state": "st-1", "codeChallenge": "ch-1", "codeChallengeMethod": "S256",
		"redirectUri": "https://skin.test/api/v1/auth/external/sso/acme/callback", "intent": "login",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	for _, want := range []string{"https://idp.example.com/authorize?", "state=st-1", "cc=ch-1", "m=S256", "i=login"} {
		if !strings.Contains(url, want) {
			t.Fatalf("authorize URL %q missing %q", url, want)
		}
	}
	if _, err := m.CallExternalAuthorize(ctx, "sso", "nope", map[string]any{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("unknown provider err = %v", err)
	}

	ident, err := m.CallExternalExchange(ctx, "sso", "acme", map[string]any{
		"code": "abc", "state": "st-1", "redirectUri": "https://skin.test/cb", "codeVerifier": "ver-1",
	})
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if ident["subject"] != "sub-abc" || ident["email"] != "user@example.com" ||
		ident["emailVerified"] != true || ident["sawVerifier"] != "ver-1" ||
		ident["sawState"] != "st-1" || ident["sawRedirect"] != "https://skin.test/cb" {
		t.Fatalf("identity = %+v", ident)
	}

	// Disable hides the entry but the manager refuses calls.
	if err := m.Disable(ctx, "sso"); err != nil {
		t.Fatal(err)
	}
	if len(m.ExternalProviders()) != 0 {
		t.Fatal("disabled provider still listed")
	}
	if _, err := m.CallExternalExchange(ctx, "sso", "acme", map[string]any{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("disabled exchange err = %v", err)
	}
}

func TestLoginProviderRegistrationErrors(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, manifest, script, want string
	}{
		{"undeclared id", loginProviderManifest, `skin.login.provider("other", {authorize:function(){return "https://x"}, exchange:function(){return {}}});`, "not declared"},
		{"missing exchange", loginProviderManifest, `skin.login.provider("acme", {authorize:function(){return "https://x"}});`, "exchange must be a function"},
		{"missing authorize", loginProviderManifest, `skin.login.provider("acme", {exchange:function(){return {}}});`, "authorize must be a function"},
		{"not registered", loginProviderManifest, `0;`, "was not registered"},
		{"missing permission", strings.Replace(loginProviderManifest, `"login:provider", `, "", 1), loginProviderScript, "login:provider permission"},
		{"duplicate", loginProviderManifest, loginProviderScript + loginProviderScript, "duplicate login provider"},
	} {
		m := newProviderHost(t, tc.manifest, tc.script)
		err := m.Enable(ctx, "sso")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: enable err = %v, want contains %q", tc.name, err, tc.want)
		}
	}
}

func TestUninstallPurgesExternalLogin(t *testing.T) {
	root := putPlugin(t, "sso", loginProviderManifest, loginProviderScript)
	var purged string
	auditDetail := map[string]any{}
	m := NewHost(RuntimeConfig{
		Dir: root, HostVersion: "0.4.0", State: newMemState(),
		PurgeExternalLogin: func(_ context.Context, name string) (int64, int64, error) {
			purged = name
			return 2, 1, nil
		},
		Audit: func(_ context.Context, action string, detail map[string]any) {
			if action == "plugin_uninstall" {
				auditDetail = detail
			}
		},
	})
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(context.Background(), "sso"); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(context.Background(), "sso", false); err != nil {
		t.Fatal(err)
	}
	if purged != "sso" {
		t.Fatalf("purge callback not called (%q)", purged)
	}
	if auditDetail["external_identities_deleted"] != int64(2) || auditDetail["external_states_deleted"] != int64(1) {
		t.Fatalf("audit detail = %+v", auditDetail)
	}
	if len(m.ExternalProviders()) != 0 {
		t.Fatal("uninstalled plugin still exposes providers")
	}
}

func TestLoginProviderCallFailures(t *testing.T) {
	ctx := context.Background()
	oldA, oldE := providerAuthorizeTimeout, providerExchangeTimeout
	providerAuthorizeTimeout = 80 * time.Millisecond
	providerExchangeTimeout = 120 * time.Millisecond
	t.Cleanup(func() { providerAuthorizeTimeout, providerExchangeTimeout = oldA, oldE })

	manifest := loginProviderManifest
	script := `
skin.login.provider("acme", {
  authorize: function (input) {
    if (input.mode === "throw") throw new Error("boom");
    if (input.mode === "number") return 42;
    if (input.mode === "empty") return "";
    if (input.mode === "loop") { while (true) {} }
    return "https://idp.example.com/authorize";
  },
  exchange: function (input) {
    if (input.mode === "throw") throw new Error("boom");
    if (input.mode === "string") return "nope";
    if (input.mode === "netblocked") return skin.net.post("https://evil.example/token", { body: "a=1" });
    if (input.mode === "badheader") return skin.net.post("https://idp.example.com/token", { headers: { "X-Nope": "1" }, body: "a=1" });
    if (input.mode === "loop") { while (true) {} }
    return { subject: "sub-ok" };
  }
});
`
	m := newProviderHost(t, manifest, script)
	if err := m.Enable(ctx, "sso"); err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"throw", "number", "empty"} {
		if _, err := m.CallExternalAuthorize(ctx, "sso", "acme", map[string]any{"mode": mode}); !errors.Is(err, ErrProviderFailed) {
			t.Fatalf("authorize %s err = %v", mode, err)
		}
	}
	for _, mode := range []string{"throw", "string"} {
		if _, err := m.CallExternalExchange(ctx, "sso", "acme", map[string]any{"mode": mode}); !errors.Is(err, ErrProviderFailed) {
			t.Fatalf("exchange %s err = %v", mode, err)
		}
	}

	start := time.Now()
	if _, err := m.CallExternalAuthorize(ctx, "sso", "acme", map[string]any{"mode": "loop"}); !errors.Is(err, ErrProviderFailed) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("authorize loop err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("authorize timeout took %v", elapsed)
	}
	start = time.Now()
	if _, err := m.CallExternalExchange(ctx, "sso", "acme", map[string]any{"mode": "loop"}); !errors.Is(err, ErrProviderFailed) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("exchange loop err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("exchange timeout took %v", elapsed)
	}

	// skin.net.post enforces its host allowlist and header allowlist before dialing.
	out, err := m.CallExternalExchange(ctx, "sso", "acme", map[string]any{"mode": "netblocked"})
	if err != nil {
		t.Fatalf("netblocked exchange: %v", err)
	}
	if out["ok"] != false {
		t.Fatalf("netblocked result = %+v", out)
	}
	em := out["error"].(map[string]any)
	if em["code"] != "net.blocked_host" {
		t.Fatalf("netblocked code = %+v", em)
	}
	out, err = m.CallExternalExchange(ctx, "sso", "acme", map[string]any{"mode": "badheader"})
	if err != nil {
		t.Fatalf("badheader exchange: %v", err)
	}
	em = out["error"].(map[string]any)
	if out["ok"] != false || em["code"] != "net.invalid_header" {
		t.Fatalf("badheader result = %+v", out)
	}
}
