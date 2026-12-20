package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/maint"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

// openStore loads config and opens the database the same way the server does
// (same SKIN_DATABASE_DSN / SKIN_DATA_DIR in the environment).
func openStore() (*config.Config, *store.Mysql, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
	}
	st, err := store.Open("", cfg.DatabaseDSN, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("store: %w", err)
	}
	return cfg, st, nil
}

// readSecretLine reads one line from stdin: the password never appears on the
// command line (where ps and shell history would keep it).
func readSecretLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		if errors.Is(err, io.EOF) {
			return "", errors.New("no password on stdin — pipe the new password as one line")
		}
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// runSetPassword is the lockout escape hatch: reset a password from the shell
// and revoke everything the account was signed in with.
func runSetPassword(args []string, stdin io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("set-password", flag.ContinueOnError)
	fs.SetOutput(stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: skin-nexus set-password <email|nickname|uid>   (the new password is read from stdin)")
	}
	ident := strings.TrimSpace(fs.Arg(0))
	if ident == "" {
		return errors.New("empty user identifier")
	}
	pw, err := readSecretLine(stdin)
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(pw) < 8 {
		return errors.New("password must be at least 8 characters")
	}

	_, st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	u, err := userByIdentifier(ctx, st, ident)
	if err != nil {
		return err
	}
	hash, err := auth.HashArgon2id(pw)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := st.SetPasswordHash(ctx, u.ID, hash); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	// Same revocation set as the web change-password flow: every web session,
	// every Yggdrasil token and every OIDC grant the user holds.
	if err := st.DeleteUserSessionsExcept(ctx, u.ID, ""); err != nil {
		return fmt.Errorf("revoke web sessions: %w", err)
	}
	if err := st.InvalidateUserTokens(ctx, u.ID); err != nil {
		return fmt.Errorf("revoke yggdrasil tokens: %w", err)
	}
	if err := st.RevokeUserAccessTokens(ctx, u.ID); err != nil {
		return fmt.Errorf("revoke oidc access tokens: %w", err)
	}
	if err := st.RevokeUserRefreshTokens(ctx, u.ID); err != nil {
		return fmt.Errorf("revoke oidc refresh tokens: %w", err)
	}
	st.InsertAudit(ctx, 0, "cli_set_password", map[string]any{"uid": u.ID})
	fmt.Fprintf(stdout, "password updated for uid %d (%s); all sessions and tokens revoked\n", u.ID, u.Nickname)
	return nil
}

func userByIdentifier(ctx context.Context, st *store.Mysql, ident string) (ygg.User, error) {
	if id, err := strconv.ParseInt(ident, 10, 64); err == nil && id > 0 {
		u, err := st.UserByID(ctx, id)
		if err == nil {
			return u, nil
		}
		if errors.Is(err, store.ErrNotFound) {
			return ygg.User{}, fmt.Errorf("user uid %d not found", id)
		}
		return ygg.User{}, err
	}
	u, err := st.UserByIdentifier(ctx, ident)
	if errors.Is(err, store.ErrNotFound) {
		return ygg.User{}, fmt.Errorf("user %q not found (looked up by email and nickname)", ident)
	}
	return u, err
}

// runClearCustomCode blanks the three page-injection options. It writes the
// options directly instead of going through appearance.Save, which also
// rewrites theme state (and would clear the active theme when no registry is
// loaded): this command must touch nothing but the three custom-code keys.
func runClearCustomCode(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("clear-custom-code", flag.ContinueOnError)
	fs.SetOutput(stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	_, st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	keys := []string{"custom_css", "custom_js", "custom_head_html"}
	hadContent := 0
	for _, key := range keys {
		v, ok, err := st.GetOption(ctx, key)
		if err != nil {
			return fmt.Errorf("read %s: %w", key, err)
		}
		if ok && v != "" {
			hadContent++
		}
		if err := st.SetOption(ctx, key, ""); err != nil {
			return fmt.Errorf("clear %s: %w", key, err)
		}
	}
	st.InsertAudit(ctx, 0, "cli_clear_custom_code", map[string]any{"cleared": hadContent})
	fmt.Fprintf(stdout, "custom code cleared (%d of 3 options had content): custom_css, custom_js, custom_head_html\n", hadContent)
	return nil
}

// runMaintenance reads or flips maintenance_enabled. The running server
// re-reads options on a short cache, so a flip applies within a few seconds
// without a restart.
func runMaintenance(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	fs.SetOutput(stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: skin-nexus maintenance [on|off|status]")
	}
	action := "status"
	if fs.NArg() == 1 {
		action = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	_, st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	switch action {
	case "status":
		enabled, _, _ := st.GetOption(ctx, "maintenance_enabled")
		block, _, _ := st.GetOption(ctx, "maintenance_block_protocols")
		msg, _, _ := st.GetOption(ctx, "maintenance_message")
		fmt.Fprintf(stdout, "maintenance: %s\n", onOff(maint.Truthy(enabled)))
		fmt.Fprintf(stdout, "block_protocols: %s\n", onOff(maint.Truthy(block)))
		fmt.Fprintf(stdout, "message: %s\n", summarizeMessage(msg))
		return nil
	case "on", "off":
		want := "0"
		if action == "on" {
			want = "1"
		}
		prev, _, err := st.GetOption(ctx, "maintenance_enabled")
		if err != nil {
			return fmt.Errorf("read maintenance_enabled: %w", err)
		}
		if err := st.SetOption(ctx, "maintenance_enabled", want); err != nil {
			return fmt.Errorf("set maintenance_enabled: %w", err)
		}
		was, now := maint.Truthy(prev), want == "1"
		if was != now {
			st.InsertAudit(ctx, 0, "cli_maintenance", map[string]any{"enabled": now, "previous": was})
			fmt.Fprintf(stdout, "maintenance: %s (takes effect within a few seconds on a running server)\n", onOff(now))
		} else {
			fmt.Fprintf(stdout, "maintenance: %s (unchanged)\n", onOff(now))
		}
		return nil
	default:
		return fmt.Errorf("unknown argument %q (want on, off or status)", action)
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func summarizeMessage(msg string) string {
	s := strings.TrimSpace(strings.ReplaceAll(msg, "\n", " "))
	if s == "" {
		return "(empty — the default maintenance text is shown)"
	}
	if runes := []rune(s); len(runes) > 80 {
		return string(runes[:80]) + "…"
	}
	return s
}
