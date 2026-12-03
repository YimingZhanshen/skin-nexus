package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/signedpkg"
)

func TestPluginStateDirAndUploadMax(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "u:p@tcp(localhost:3306)/x")
	t.Setenv("SKIN_DATA_DIR", t.TempDir())
	t.Setenv("SKIN_PLUGIN_STATE_DIR", "")
	t.Setenv("SKIN_PLUGIN_UPLOAD_MAX", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PluginStateDir != filepath.Join(c.PluginsDir, ".state") {
		t.Fatalf("state dir = %s", c.PluginStateDir)
	}
	if c.PluginUploadMax != 64<<20 {
		t.Fatalf("upload max = %d", c.PluginUploadMax)
	}

	custom := t.TempDir()
	t.Setenv("SKIN_PLUGIN_STATE_DIR", custom)
	t.Setenv("SKIN_PLUGIN_UPLOAD_MAX", "1024")
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PluginStateDir != custom || c.PluginUploadMax != 1024 {
		t.Fatalf("custom = %s/%d", c.PluginStateDir, c.PluginUploadMax)
	}
}

func TestMarketDefaultsAndDisable(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "u:p@tcp(localhost:3306)/x")
	t.Setenv("SKIN_DATA_DIR", t.TempDir())

	unset := func(keys ...string) {
		for _, k := range keys {
			t.Setenv(k, "placeholder")
			_ = os.Unsetenv(k)
		}
	}

	unset("SKIN_PLUGIN_MARKET_URL", "SKIN_PLUGIN_TRUST_KEYS", "SKIN_THEME_MARKET_URL", "SKIN_THEME_TRUST_KEYS")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PluginMarketURL != OfficialPluginMarketURL || c.PluginTrustKeys != OfficialPluginTrustKeys {
		t.Fatalf("plugin defaults = %q/%q", c.PluginMarketURL, c.PluginTrustKeys)
	}
	if c.ThemeMarketURL != OfficialThemeMarketURL || c.ThemeTrustKeys != OfficialThemeTrustKeys {
		t.Fatalf("theme defaults = %q/%q", c.ThemeMarketURL, c.ThemeTrustKeys)
	}
	// The compiled-in keyrings must actually parse and stay independent.
	for _, keys := range []string{c.PluginTrustKeys, c.ThemeTrustKeys} {
		if _, err := signedpkg.ParseKeys(keys); err != nil {
			t.Fatalf("official keyring %q: %v", keys, err)
		}
	}
	if c.PluginTrustKeys == c.ThemeTrustKeys {
		t.Fatal("plugin and theme markets must not share a keyring")
	}

	t.Setenv("SKIN_PLUGIN_MARKET_URL", "")
	t.Setenv("SKIN_PLUGIN_TRUST_KEYS", "")
	t.Setenv("SKIN_THEME_MARKET_URL", "")
	t.Setenv("SKIN_THEME_TRUST_KEYS", "")
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PluginMarketURL != "" || c.PluginTrustKeys != "" || c.ThemeMarketURL != "" || c.ThemeTrustKeys != "" {
		t.Fatalf("explicit empty should disable, got %+v", []string{c.PluginMarketURL, c.PluginTrustKeys, c.ThemeMarketURL, c.ThemeTrustKeys})
	}
}

// TestSMTPPanelMapHidesThePassword: the mailer needs the credential, the
// settings panel must not see it. One struct feeds both, and the difference is
// this one field — so the check is that the two maps are the same shape and
// differ only there.
func TestSMTPPanelMapHidesThePassword(t *testing.T) {
	s := SMTPConfig{Host: "smtp.test", Port: "465", User: "bot", Pass: "hunter2", From: "bot@test"}
	full, panel := s.Map(), s.PanelMap()
	if len(full) != len(panel) {
		t.Fatalf("key sets diverged: %d vs %d", len(full), len(panel))
	}
	for k, v := range full {
		pv, ok := panel[k]
		if !ok {
			t.Fatalf("PanelMap lost %s", k)
		}
		if k == "smtp_pass" {
			if pv != "" {
				t.Errorf("PanelMap still carries the password: %q", pv)
			}
			continue
		}
		if pv != v {
			t.Errorf("PanelMap[%s] = %q, want %q", k, pv, v)
		}
	}
	if full["smtp_pass"] != "hunter2" {
		t.Error("Map() must keep the password: the mailer builds its auth from it")
	}
}

func TestSMTPPortDefault(t *testing.T) {
	t.Setenv("SKIN_SMTP_HOST", "smtp.test")
	c := loadSMTP()
	if c.Port != "465" {
		t.Errorf("unset SKIN_SMTP_PORT gave %q, want the documented 465 default", c.Port)
	}
}

func TestServerAccessDeletionGraceHours(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "u:p@tcp(localhost:3306)/x")
	t.Setenv("SKIN_DATA_DIR", t.TempDir())
	t.Setenv("SKIN_SERVERACCESS_DELETION_GRACE_HOURS", "")
	loadGrace := func() int {
		t.Helper()
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return c.ServerAccessDeletionGraceHours
	}
	if got := loadGrace(); got != 168 {
		t.Fatalf("default deletion grace = %d hours, want 168", got)
	}
	t.Setenv("SKIN_SERVERACCESS_DELETION_GRACE_HOURS", "48")
	if got := loadGrace(); got != 48 {
		t.Fatalf("configured deletion grace = %d hours, want 48", got)
	}
	for _, invalid := range []string{"0", "-1", "8761", "not-a-number"} {
		t.Setenv("SKIN_SERVERACCESS_DELETION_GRACE_HOURS", invalid)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SKIN_SERVERACCESS_DELETION_GRACE_HOURS") {
			t.Fatalf("invalid deletion grace %q must fail validation, got %v", invalid, err)
		}
	}
}

func TestServerAccessEnabledDefaultsOffAndValidatesEnv(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "u:p@tcp(localhost:3306)/x")
	t.Setenv("SKIN_DATA_DIR", t.TempDir())
	t.Setenv("SKIN_SERVERACCESS_ENABLED", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.ServerAccessEnabled {
		t.Fatal("server access must default off")
	}

	t.Setenv("SKIN_SERVERACCESS_ENABLED", "true")
	c, err = Load()
	if err != nil || !c.ServerAccessEnabled {
		t.Fatalf("explicit env enable = %v, err %v", c.ServerAccessEnabled, err)
	}

	t.Setenv("SKIN_SERVERACCESS_ENABLED", "not-a-bool")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "SKIN_SERVERACCESS_ENABLED") {
		t.Fatalf("invalid enable value must fail validation, got %v", err)
	}
}

// The environment accepts the same boolean spellings the settings panel
// normalizes. "on"/"yes" in the deploy notes must not be a startup error, and
// IndexNow must not silently ignore "1".
func TestBooleanEnvAcceptsPanelSpellings(t *testing.T) {
	t.Setenv("SKIN_DATABASE_DSN", "u:p@tcp(localhost:3306)/x")
	t.Setenv("SKIN_DATA_DIR", t.TempDir())
	load := func() *Config {
		t.Helper()
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, v := range []string{"1", "true", "on", "yes", "ON", " yes "} {
		t.Setenv("SKIN_SERVERACCESS_ENABLED", v)
		if !load().ServerAccessEnabled {
			t.Fatalf("SKIN_SERVERACCESS_ENABLED=%q did not enable", v)
		}
	}
	for _, v := range []string{"0", "false", "off", "no", "OFF"} {
		t.Setenv("SKIN_SERVERACCESS_ENABLED", v)
		if load().ServerAccessEnabled {
			t.Fatalf("SKIN_SERVERACCESS_ENABLED=%q did not disable", v)
		}
	}
	for _, v := range []string{"1", "on", "yes"} {
		t.Setenv("SKIN_INDEXNOW_ENABLED", v)
		if !load().IndexNowEnabled {
			t.Fatalf("SKIN_INDEXNOW_ENABLED=%q did not enable", v)
		}
	}
	t.Setenv("SKIN_INDEXNOW_ENABLED", "off")
	if load().IndexNowEnabled {
		t.Fatal("SKIN_INDEXNOW_ENABLED=off left the feature on")
	}
	t.Setenv("SKIN_INDEXNOW_ENABLED", "maybe")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SKIN_INDEXNOW_ENABLED") {
		t.Fatalf("invalid IndexNow boolean must fail validation, got %v", err)
	}
}
