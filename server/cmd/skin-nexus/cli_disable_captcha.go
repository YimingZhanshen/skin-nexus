package main

// disable-captcha (M4): the lockout escape hatch for a broken captcha setup —
// an expired provider key, a provider unreachable from this host, or a super
// admin kept out by the fail-closed 503s. It sets captcha_provider to none;
// the site key and secret stay stored so fixing the problem and re-saving the
// provider is all it takes to turn the check back on.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"skin-nexus/server/internal/captcha"
)

func runDisableCaptcha(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("disable-captcha", flag.ContinueOnError)
	fs.SetOutput(stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: skin-nexus disable-captcha")
	}
	_, st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	prev := captcha.ProviderNone
	if v, ok, err := st.GetOption(ctx, "captcha_provider"); err == nil && ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			prev = trimmed
		}
	}
	if prev == captcha.ProviderNone {
		fmt.Fprintln(stdout, "captcha is not enabled; nothing changed")
		return nil
	}
	if err := st.SetOption(ctx, "captcha_provider", captcha.ProviderNone); err != nil {
		return fmt.Errorf("disable captcha: %w", err)
	}
	st.InsertAudit(ctx, 0, "cli_disable_captcha", map[string]any{"previous": prev})
	fmt.Fprintf(stdout, "captcha disabled (provider was %s); the saved keys were kept\n", prev)
	return nil
}
