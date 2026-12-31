package doctor

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/store"
)

type fixture struct {
	root string
	cfg  *config.Config
	opts Options
}

func writeTestSignKey(t *testing.T, path string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	raw := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	for _, d := range []string{"textures", "themes", "plugins"} {
		if err := os.MkdirAll(filepath.Join(dataDir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dsn := "sqlite:" + filepath.Join(root, "site.db")
	migrationsDir := filepath.Join("..", "..", "migrations")
	st, err := store.Open("", dsn, nil)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := migrate.ApplySQLDirTracked(st.DB(), migrationsDir, st.Engine()); err != nil {
		_ = st.Close()
		t.Fatalf("apply migrations: %v", err)
	}
	_ = st.Close()

	webDist := filepath.Join(root, "web", "dist")
	if err := os.MkdirAll(webDist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDist, "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	signKey := filepath.Join(root, "sign-key.pem")
	writeTestSignKey(t, signKey)

	cfg := &config.Config{
		Listen:          ":8080",
		SiteName:        "SkinSite",
		Environment:     "test",
		DatabaseDSN:     dsn,
		DataDir:         dataDir,
		TexturesDir:     filepath.Join(dataDir, "textures"),
		ThemesDir:       filepath.Join(dataDir, "themes"),
		PluginsDir:      filepath.Join(dataDir, "plugins"),
		PluginStateDir:  filepath.Join(dataDir, "plugins", ".state"),
		PluginMarketURL: config.OfficialPluginMarketURL,
		PluginTrustKeys: config.OfficialPluginTrustKeys,
		ThemeMarketURL:  config.OfficialThemeMarketURL,
		ThemeTrustKeys:  config.OfficialThemeTrustKeys,
		SignKeyPath:     signKey,
		MigrationsDir:   migrationsDir,
		SMTP:            config.SMTPConfig{Port: "465"},
	}
	return &fixture{
		root: root, cfg: cfg,
		opts: Options{Config: cfg, WebDist: webDist, UnknownEnv: []string{}},
	}
}

func findCheck(t *testing.T, rep Report, id string) Check {
	t.Helper()
	for _, c := range rep.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %q in %+v", id, rep.Checks)
	return Check{}
}

var (
	reVersion = regexp.MustCompile(`version=[0-9A-Za-z._-]+`)
	reFP      = regexp.MustCompile(`SHA256:[0-9a-f]+`)
)

// normalizeJSON turns machine-specific values (temp paths, engine version,
// key fingerprint) into fixed placeholders so one report can be compared with
// a literal golden.
func normalizeJSON(t *testing.T, out, root string) string {
	t.Helper()
	esc, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(out, string(esc[1:len(esc)-1]), "$ROOT")
	s = strings.ReplaceAll(s, `\\`, "/")
	s = reVersion.ReplaceAllStringFunc(s, func(string) string { return "version=$VER" })
	s = reFP.ReplaceAllStringFunc(s, func(string) string { return "SHA256:$FP" })
	return s
}

const healthyJSON = `{
  "checks": [
    {
      "id": "config",
      "state": "ok",
      "detail": "site=SkinSite listen=:8080 data_dir=$ROOT/data"
    },
    {
      "id": "env",
      "state": "ok",
      "detail": "no unknown SKIN_* variables"
    },
    {
      "id": "database",
      "state": "ok",
      "detail": "engine=sqlite version=$VER"
    },
    {
      "id": "migrations",
      "state": "ok",
      "detail": "up to date"
    },
    {
      "id": "dirs",
      "state": "ok",
      "detail": "4 directories writable (logs dir is created on first boot)"
    },
    {
      "id": "backups",
      "state": "ok",
      "detail": "no pre-migrate backups yet"
    },
    {
      "id": "web_assets",
      "state": "ok",
      "detail": "$ROOT/web/dist/index.html"
    },
    {
      "id": "signing_key",
      "state": "ok",
      "detail": "$ROOT/sign-key.pem SHA256:$FP"
    },
    {
      "id": "keyring",
      "state": "ok",
      "detail": "plugins=1 themes=1"
    },
    {
      "id": "smtp",
      "state": "skip",
      "detail": "not configured"
    },
    {
      "id": "plugins",
      "state": "ok",
      "detail": "no plugins installed"
    }
  ]
}
`

func TestHealthyReportJSONGolden(t *testing.T) {
	f := newFixture(t)
	rep := Run(context.Background(), f.opts)
	if rep.Failed() {
		t.Fatalf("healthy fixture reported failure: %+v", rep.Checks)
	}
	var buf bytes.Buffer
	if err := WriteJSON(&buf, rep); err != nil {
		t.Fatal(err)
	}
	got := normalizeJSON(t, buf.String(), f.root)
	if got != healthyJSON {
		t.Errorf("json report mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, healthyJSON)
	}
}

func TestHealthyReportText(t *testing.T) {
	f := newFixture(t)
	rep := Run(context.Background(), f.opts)
	var buf bytes.Buffer
	WriteText(&buf, rep)
	out := buf.String()
	for _, want := range []string{
		"ok   config       site=SkinSite listen=:8080",
		"ok   database     engine=sqlite version=",
		"ok   backups      no pre-migrate backups yet",
		"skip smtp         not configured",
		"ok   plugins      no plugins installed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text report missing %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "doctor: 10 ok, 0 warn, 0 fail, 1 skip\n") {
		t.Errorf("summary line wrong:\n%s", out)
	}
}

func TestBrokenItemsFailOrWarnInPlace(t *testing.T) {
	t.Run("missing signing key", func(t *testing.T) {
		f := newFixture(t)
		if err := os.Remove(f.cfg.SignKeyPath); err != nil {
			t.Fatal(err)
		}
		rep := Run(context.Background(), f.opts)
		c := findCheck(t, rep, "signing_key")
		if c.State != Fail || !strings.Contains(c.Detail, "missing") {
			t.Errorf("signing_key = %+v, want fail with missing", c)
		}
		if !rep.Failed() {
			t.Error("missing signing key must fail the report")
		}
		// Doctor must not have generated a key as a side effect.
		if _, err := os.Stat(f.cfg.SignKeyPath); err == nil {
			t.Error("doctor wrote a signing key")
		}
		if findCheck(t, rep, "database").State != OK {
			t.Error("one broken item hid the database check")
		}
	})

	t.Run("garbage signing key", func(t *testing.T) {
		f := newFixture(t)
		if err := os.WriteFile(f.cfg.SignKeyPath, []byte("not a pem"), 0o600); err != nil {
			t.Fatal(err)
		}
		c := findCheck(t, Run(context.Background(), f.opts), "signing_key")
		if c.State != Fail || !strings.Contains(c.Detail, "no PEM block") {
			t.Errorf("signing_key = %+v", c)
		}
	})

	t.Run("missing web dist", func(t *testing.T) {
		f := newFixture(t)
		if err := os.RemoveAll(f.opts.WebDist); err != nil {
			t.Fatal(err)
		}
		c := findCheck(t, Run(context.Background(), f.opts), "web_assets")
		if c.State != Fail || !strings.Contains(c.Detail, "missing") {
			t.Errorf("web_assets = %+v", c)
		}
	})

	t.Run("textures dir missing", func(t *testing.T) {
		f := newFixture(t)
		if err := os.RemoveAll(f.cfg.TexturesDir); err != nil {
			t.Fatal(err)
		}
		rep := Run(context.Background(), f.opts)
		c := findCheck(t, rep, "dirs")
		if c.State != Fail || !strings.Contains(c.Detail, "textures") || !strings.Contains(c.Detail, "missing") {
			t.Errorf("dirs = %+v", c)
		}
		if !rep.Failed() {
			t.Error("unwritable data dir must fail the report")
		}
	})

	t.Run("pending migrations", func(t *testing.T) {
		f := newFixture(t)
		freshDSN := "sqlite:" + filepath.Join(f.root, "fresh.db")
		f.cfg.DatabaseDSN = freshDSN
		rep := Run(context.Background(), f.opts)
		c := findCheck(t, rep, "migrations")
		files, _ := filepath.Glob(filepath.Join(f.cfg.MigrationsDir, "sqlite", "*.sql"))
		want := fmt.Sprintf("%d pending: ", len(files))
		if c.State != Fail || !strings.HasPrefix(c.Detail, want) {
			t.Errorf("migrations = %+v, want detail prefix %q", c, want)
		}
		if findCheck(t, rep, "database").State != OK {
			t.Error("fresh sqlite db should connect")
		}
	})

	t.Run("unknown env warns only", func(t *testing.T) {
		f := newFixture(t)
		f.opts.UnknownEnv = []string{"SKIN_TYPO", "SKIN_OTHER"}
		rep := Run(context.Background(), f.opts)
		c := findCheck(t, rep, "env")
		if c.State != Warn || !strings.Contains(c.Detail, "SKIN_TYPO, SKIN_OTHER") {
			t.Errorf("env = %+v", c)
		}
		if rep.Failed() {
			t.Error("unknown env must warn, not fail")
		}
	})

	t.Run("bad plugin manifest warns", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.cfg.PluginsDir, "broken")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		c := findCheck(t, Run(context.Background(), f.opts), "plugins")
		if c.State != Warn || !strings.Contains(c.Detail, "broken") {
			t.Errorf("plugins = %+v", c)
		}
	})

	t.Run("readable plugin manifest counts", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.cfg.PluginsDir, "demo")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"),
			[]byte(`{"name":"demo","version":"1.0.0"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		c := findCheck(t, Run(context.Background(), f.opts), "plugins")
		if c.State != OK || c.Detail != "1 plugin(s) readable" {
			t.Errorf("plugins = %+v", c)
		}
	})

	t.Run("logs dir writable and backups reported", func(t *testing.T) {
		f := newFixture(t)
		if err := os.MkdirAll(filepath.Join(f.cfg.DataDir, "logs"), 0o700); err != nil {
			t.Fatal(err)
		}
		backupDir := filepath.Join(f.cfg.DataDir, "backups")
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(backupDir, "pre-migrate-20261221-040000.db"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep := Run(context.Background(), f.opts)
		if c := findCheck(t, rep, "dirs"); c.State != OK || c.Detail != "5 directories writable" {
			t.Errorf("dirs = %+v", c)
		}
		c := findCheck(t, rep, "backups")
		if c.State != OK || !strings.Contains(c.Detail, "pre-migrate-20261221-040000.db") || !strings.Contains(c.Detail, "time=") {
			t.Errorf("backups = %+v", c)
		}
	})

	t.Run("invalid trust key fails keyring", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.PluginTrustKeys = "market:not-base64"
		c := findCheck(t, Run(context.Background(), f.opts), "keyring")
		if c.State != Fail || !strings.Contains(c.Detail, "SKIN_PLUGIN_TRUST_KEYS") {
			t.Errorf("keyring = %+v", c)
		}
		if strings.Contains(c.Detail, "not-base64") {
			t.Errorf("keyring detail echoed the raw key material: %s", c.Detail)
		}
	})

	t.Run("market without keys fails keyring", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.PluginTrustKeys = ""
		f.cfg.ThemeTrustKeys = ""
		c := findCheck(t, Run(context.Background(), f.opts), "keyring")
		if c.State != Fail || !strings.Contains(c.Detail, "no trusted keys") {
			t.Errorf("keyring = %+v", c)
		}
	})

	t.Run("market disabled without keys skips keyring", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.PluginTrustKeys = ""
		f.cfg.ThemeTrustKeys = ""
		f.cfg.PluginMarketURL = ""
		f.cfg.ThemeMarketURL = ""
		c := findCheck(t, Run(context.Background(), f.opts), "keyring")
		if c.State != Skip {
			t.Errorf("keyring = %+v, want skip", c)
		}
	})
}

func TestUnreachableDatabaseDegrades(t *testing.T) {
	f := newFixture(t)
	f.cfg.DatabaseDSN = "sqlite:" + filepath.Join(f.root, "no-such-dir", "x.db")
	rep := Run(context.Background(), f.opts)
	if findCheck(t, rep, "database").State != Fail {
		t.Errorf("database = %+v, want fail", findCheck(t, rep, "database"))
	}
	if findCheck(t, rep, "migrations").State != Skip {
		t.Errorf("migrations = %+v, want skip without a database", findCheck(t, rep, "migrations"))
	}
	if findCheck(t, rep, "smtp").State != Skip {
		t.Errorf("smtp = %+v, want skip when nothing is configured", findCheck(t, rep, "smtp"))
	}
	if findCheck(t, rep, "config").State != OK || findCheck(t, rep, "dirs").State != OK {
		t.Error("unrelated checks must still run when the database is down")
	}
}

func TestConfigLoadFailureSkipsTheRest(t *testing.T) {
	rep := Run(context.Background(), Options{
		ConfigErr:  errors.New("config: SKIN_DATABASE_DSN is required"),
		WebDist:    "web/dist",
		UnknownEnv: []string{},
	})
	if len(rep.Checks) != 11 {
		t.Fatalf("got %d checks, want the full closed set of 11", len(rep.Checks))
	}
	if c := rep.Checks[0]; c.ID != "config" || c.State != Fail || !strings.Contains(c.Detail, "SKIN_DATABASE_DSN") {
		t.Errorf("first check = %+v", c)
	}
	// env does not need the config and still runs.
	if c := rep.Checks[1]; c.ID != "env" || c.State != OK {
		t.Errorf("env check = %+v, want ok without config", c)
	}
	for _, c := range rep.Checks[2:] {
		if c.State != Skip {
			t.Errorf("check %s = %s, want skip without config", c.ID, c.State)
		}
	}
	if !rep.Failed() {
		t.Error("config failure must fail the report")
	}
}

func TestSMTPChecksFollowConfigFrom(t *testing.T) {
	t.Run("complete config is ok", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.SMTP = config.SMTPConfig{Host: "smtp.example.test", Port: "587", From: "noreply@example.test"}
		c := findCheck(t, Run(context.Background(), f.opts), "smtp")
		if c.State != OK || c.Detail != "smtp.example.test:587 from noreply@example.test" {
			t.Errorf("smtp = %+v", c)
		}
	})
	t.Run("host without sender is a fail", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.SMTP = config.SMTPConfig{Host: "smtp.example.test", Port: "465"}
		c := findCheck(t, Run(context.Background(), f.opts), "smtp")
		if c.State != Fail || !strings.Contains(c.Detail, "smtp_host") {
			t.Errorf("smtp = %+v", c)
		}
	})
	t.Run("user doubles as sender", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.SMTP = config.SMTPConfig{Host: "smtp.example.test", Port: "465", User: "u@example.test"}
		c := findCheck(t, Run(context.Background(), f.opts), "smtp")
		if c.State != OK || c.Detail != "smtp.example.test:465 from u@example.test" {
			t.Errorf("smtp = %+v", c)
		}
	})
}
