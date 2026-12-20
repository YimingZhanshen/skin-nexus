// Package doctor answers "is this deployment healthy enough to serve?" without
// writing anything a running site depends on: configuration, unread
// environment variables, the database and its schema watermark, writable data
// directories (the log directory included once it exists), the newest
// pre-migration backup, the SPA bundle, the Yggdrasil signing key, the market
// keyrings, SMTP completeness and the plugin directory.
//
// The set of checks is closed and ordered, so two runs over the same state
// print the same report. Every check that needs the database degrades to skip
// when it cannot be reached: one broken item must not hide the state of the
// other ten.
package doctor

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"skin-nexus/server/internal/backup"
	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/mailer"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/signedpkg"
	"skin-nexus/server/internal/store"
)

// States a check can end in. `warn` is a real finding an operator should fix
// but the site still works; `fail` is what makes the CLI exit 1.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
	Skip = "skip"
)

// Check is one row of the report.
type Check struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Report is the ordered list of check results.
type Report struct {
	Checks []Check `json:"checks"`
}

// Failed reports whether any check ended in Fail (drives the exit code).
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.State == Fail {
			return true
		}
	}
	return false
}

// Options is what the caller knows before any I/O: the loaded configuration
// (or the error that stopped it loading), the SPA bundle directory and the
// unread SKIN_* names. A nil UnknownEnv falls back to config.UnknownEnv().
type Options struct {
	Config     *config.Config
	ConfigErr  error
	WebDist    string
	UnknownEnv []string
}

// Run executes every check in a fixed order.
func Run(ctx context.Context, opts Options) Report {
	rep := Report{Checks: make([]Check, 0, 11)}
	cfg := opts.Config

	if opts.ConfigErr != nil || cfg == nil {
		err := opts.ConfigErr
		if err == nil {
			err = errors.New("configuration was not loaded")
		}
		rep.Checks = append(rep.Checks, Check{ID: "config", State: Fail, Detail: err.Error()})
	} else {
		rep.Checks = append(rep.Checks, Check{ID: "config", State: OK,
			Detail: fmt.Sprintf("site=%s listen=%s data_dir=%s", cfg.SiteName, cfg.Listen, cfg.DataDir)})
	}

	unknown := opts.UnknownEnv
	if unknown == nil {
		unknown = config.UnknownEnv()
	}
	if len(unknown) == 0 {
		rep.Checks = append(rep.Checks, Check{ID: "env", State: OK, Detail: "no unknown SKIN_* variables"})
	} else {
		rep.Checks = append(rep.Checks, Check{ID: "env", State: Warn,
			Detail: "unread SKIN_* variables: " + strings.Join(unknown, ", ")})
	}

	if cfg == nil {
		for _, id := range []string{"database", "migrations", "dirs", "backups", "web_assets", "signing_key", "keyring", "smtp", "plugins"} {
			rep.Checks = append(rep.Checks, Check{ID: id, State: Skip, Detail: "config unavailable"})
		}
		return rep
	}

	st, dbCheck := checkDatabase(ctx, cfg)
	rep.Checks = append(rep.Checks, dbCheck)
	if st != nil {
		defer st.Close()
	}

	rep.Checks = append(rep.Checks,
		checkMigrations(ctx, cfg, st),
		checkDirs(cfg),
		checkBackups(cfg),
		checkWebAssets(opts.WebDist),
		checkSigningKey(cfg),
		checkKeyring(cfg),
		checkSMTP(ctx, cfg, st),
		checkPlugins(cfg),
	)
	return rep
}

func checkDatabase(ctx context.Context, cfg *config.Config) (*store.Mysql, Check) {
	st, err := store.Open("", cfg.DatabaseDSN, nil)
	if err != nil {
		return nil, Check{ID: "database", State: Fail, Detail: err.Error()}
	}
	var q string
	switch st.Engine() {
	case dialect.SQLite:
		q = "SELECT sqlite_version()"
	case dialect.Postgres:
		q = "SELECT current_setting('server_version')"
	default:
		q = "SELECT VERSION()"
	}
	var version string
	if err := st.DB().QueryRowContext(ctx, q).Scan(&version); err != nil {
		_ = st.Close()
		return nil, Check{ID: "database", State: Fail, Detail: "connected, version query failed: " + err.Error()}
	}
	return st, Check{ID: "database", State: OK, Detail: fmt.Sprintf("engine=%s version=%s", st.Engine(), version)}
}

func checkMigrations(ctx context.Context, cfg *config.Config, st *store.Mysql) Check {
	if st == nil {
		return Check{ID: "migrations", State: Skip, Detail: "database unavailable"}
	}
	pending, err := migrate.PendingFiles(st.DB(), cfg.MigrationsDir, st.Engine())
	if err != nil {
		return Check{ID: "migrations", State: Fail, Detail: err.Error()}
	}
	if len(pending) == 0 {
		return Check{ID: "migrations", State: OK, Detail: "up to date"}
	}
	names := pending
	if len(names) > 5 {
		names = names[:5]
	}
	detail := fmt.Sprintf("%d pending: %s", len(pending), strings.Join(names, ", "))
	if len(pending) > len(names) {
		detail += fmt.Sprintf(" (+%d more)", len(pending)-len(names))
	}
	return Check{ID: "migrations", State: Fail, Detail: detail}
}

func checkDirs(cfg *config.Config) Check {
	probes := []struct{ name, path string }{
		{"data", cfg.DataDir},
		{"textures", cfg.TexturesDir},
		{"themes", cfg.ThemesDir},
		{"plugins", cfg.PluginsDir},
	}
	var bad []string
	for _, p := range probes {
		if err := probeWritable(p.path); err != nil {
			bad = append(bad, p.name+" ("+p.path+"): "+err.Error())
		}
	}
	// The log directory is created by the logging installer at boot; before the
	// first boot that writes logs it does not exist yet, which is not a fault.
	logsDir := filepath.Join(cfg.DataDir, "logs")
	logsWritable := false
	if info, err := os.Stat(logsDir); err == nil {
		if !info.IsDir() {
			bad = append(bad, "logs ("+logsDir+"): not a directory")
		} else if err := probeWritable(logsDir); err != nil {
			bad = append(bad, "logs ("+logsDir+"): "+err.Error())
		} else {
			logsWritable = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		bad = append(bad, "logs ("+logsDir+"): missing or unreadable")
	}
	if len(bad) > 0 {
		return Check{ID: "dirs", State: Fail, Detail: strings.Join(bad, "; ")}
	}
	if logsWritable {
		return Check{ID: "dirs", State: OK, Detail: fmt.Sprintf("%d directories writable", len(probes)+1)}
	}
	return Check{ID: "dirs", State: OK, Detail: fmt.Sprintf("%d directories writable (logs dir is created on first boot)", len(probes))}
}

// checkBackups reports the newest automatic pre-migration snapshot, when one
// exists. Sites that have never had a pending migration simply have none yet.
func checkBackups(cfg *config.Config) Check {
	dir := filepath.Join(cfg.DataDir, backup.DirName)
	name, size, mod, ok := backup.Latest(dir)
	if !ok {
		if _, err := os.Stat(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Check{ID: "backups", State: Warn, Detail: "backup directory unreadable: " + err.Error()}
		}
		return Check{ID: "backups", State: OK, Detail: "no pre-migrate backups yet"}
	}
	return Check{ID: "backups", State: OK,
		Detail: fmt.Sprintf("latest=%s size=%d time=%s", name, size, mod.UTC().Format(time.RFC3339))}
}

// probeWritable creates and removes one temp file, leaving nothing behind.
func probeWritable(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return errors.New("missing or unreadable")
	}
	if !info.IsDir() {
		return errors.New("not a directory")
	}
	f, err := os.CreateTemp(dir, ".doctor-probe-*")
	if err != nil {
		return errors.New("not writable")
	}
	name := f.Name()
	_, werr := f.Write([]byte("ok"))
	cerr := f.Close()
	rerr := os.Remove(name)
	switch {
	case werr != nil:
		return errors.New("write failed")
	case cerr != nil:
		return errors.New("close failed")
	case rerr != nil:
		return errors.New("temp file left behind")
	}
	return nil
}

func checkWebAssets(webDist string) Check {
	if strings.TrimSpace(webDist) == "" {
		return Check{ID: "web_assets", State: Skip, Detail: "web dist not configured"}
	}
	idx := filepath.Join(webDist, "index.html")
	if st, err := os.Stat(idx); err != nil || st.IsDir() {
		return Check{ID: "web_assets", State: Fail, Detail: "missing " + idx}
	}
	return Check{ID: "web_assets", State: OK, Detail: idx}
}

// checkSigningKey validates the Yggdrasil RSA key the way ygg.NewLocalSigner
// would, minus the generate-on-missing side effect: doctor must never write.
func checkSigningKey(cfg *config.Config) Check {
	p := cfg.SignKeyPath
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return Check{ID: "signing_key", State: Fail, Detail: "missing (generated on first server boot): " + p}
		}
		return Check{ID: "signing_key", State: Fail, Detail: err.Error()}
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return Check{ID: "signing_key", State: Fail, Detail: p + ": no PEM block"}
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return Check{ID: "signing_key", State: Fail, Detail: p + ": " + err.Error()}
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return Check{ID: "signing_key", State: Fail, Detail: p + ": not an RSA key"}
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return Check{ID: "signing_key", State: Fail, Detail: p + ": " + err.Error()}
	}
	sum := sha256.Sum256(der)
	return Check{ID: "signing_key", State: OK, Detail: fmt.Sprintf("%s SHA256:%x", p, sum[:8])}
}

func checkKeyring(cfg *config.Config) Check {
	var problems []string
	pluginKeys, themeKeys := 0, 0
	if strings.TrimSpace(cfg.PluginTrustKeys) != "" {
		if keys, err := signedpkg.ParseKeys(cfg.PluginTrustKeys); err != nil {
			problems = append(problems, "SKIN_PLUGIN_TRUST_KEYS: "+err.Error())
		} else {
			pluginKeys = len(keys)
		}
	}
	if strings.TrimSpace(cfg.ThemeTrustKeys) != "" {
		if keys, err := signedpkg.ParseKeys(cfg.ThemeTrustKeys); err != nil {
			problems = append(problems, "SKIN_THEME_TRUST_KEYS: "+err.Error())
		} else {
			themeKeys = len(keys)
		}
	}
	if pluginKeys == 0 && strings.TrimSpace(cfg.PluginMarketURL) != "" {
		problems = append(problems, "plugin market is set but no trusted keys are configured")
	}
	if themeKeys == 0 && strings.TrimSpace(cfg.ThemeMarketURL) != "" {
		problems = append(problems, "theme market is set but no trusted keys are configured")
	}
	if len(problems) > 0 {
		return Check{ID: "keyring", State: Fail, Detail: strings.Join(problems, "; ")}
	}
	if pluginKeys == 0 && themeKeys == 0 {
		return Check{ID: "keyring", State: Skip, Detail: "markets off, no trusted keys"}
	}
	return Check{ID: "keyring", State: OK, Detail: fmt.Sprintf("plugins=%d themes=%d", pluginKeys, themeKeys)}
}

// checkSMTP asks mailer.ConfigFrom the same question the reset flow does, with
// the panel option winning over the env fallback per key. No network I/O.
func checkSMTP(ctx context.Context, cfg *config.Config, st *store.Mysql) Check {
	env := cfg.SMTP.Map()
	lookup := func(key string) string {
		if st != nil {
			if v, ok, err := st.GetOption(ctx, key); err == nil && ok {
				return v
			}
		}
		return env[key]
	}
	if mc := mailer.ConfigFrom(lookup, cfg.SiteName); mc != nil {
		from := mc.From
		if from == "" {
			from = mc.User
		}
		return Check{ID: "smtp", State: OK, Detail: fmt.Sprintf("%s:%d from %s", mc.Host, mc.Port, from)}
	}
	if host := strings.TrimSpace(lookup("smtp_host")); host != "" {
		return Check{ID: "smtp", State: Fail, Detail: "smtp_host is " + host + " but neither smtp_from nor smtp_user is set"}
	}
	return Check{ID: "smtp", State: Skip, Detail: "not configured"}
}

// checkPlugins reads each plugin directory's manifest shallowly: whether the
// host can scan the directory at all. It does not start plugins or validate the
// full manifest (that is the host's job and needs a state store).
func checkPlugins(cfg *config.Config) Check {
	entries, err := os.ReadDir(cfg.PluginsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return Check{ID: "plugins", State: OK, Detail: "no plugins directory yet"}
		}
		return Check{ID: "plugins", State: Fail, Detail: err.Error()}
	}
	total := 0
	var bad []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		total++
		raw, err := os.ReadFile(filepath.Join(cfg.PluginsDir, e.Name(), "plugin.json"))
		if err != nil {
			bad = append(bad, e.Name())
			continue
		}
		var m struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Version) == "" {
			bad = append(bad, e.Name())
		}
	}
	if len(bad) > 0 {
		return Check{ID: "plugins", State: Warn,
			Detail: fmt.Sprintf("unreadable manifest: %s (%d scanned)", strings.Join(bad, ", "), total)}
	}
	if total == 0 {
		return Check{ID: "plugins", State: OK, Detail: "no plugins installed"}
	}
	return Check{ID: "plugins", State: OK, Detail: fmt.Sprintf("%d plugin(s) readable", total)}
}

// WriteText prints one aligned line per check plus a summary line.
func WriteText(w io.Writer, r Report) {
	counts := map[string]int{}
	for _, c := range r.Checks {
		counts[c.State]++
		line := fmt.Sprintf("%-4s %-12s %s", c.State, c.ID, c.Detail)
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	fmt.Fprintf(w, "doctor: %d ok, %d warn, %d fail, %d skip\n",
		counts[OK], counts[Warn], counts[Fail], counts[Skip])
}

// WriteJSON prints {"checks":[{"id","state","detail"}]}.
func WriteJSON(w io.Writer, r Report) error {
	if r.Checks == nil {
		r.Checks = []Check{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}
