package main

// disable-2fa (M3): the lockout escape hatch for a player who lost both their
// authenticator and their backup codes. It clears the TOTP row (pending or
// confirmed) and every backup code, so the next web/launcher sign-in is
// password-only. Unlike set-password it does not revoke sessions or tokens:
// the account is the same person, only the second factor is removed.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"skin-nexus/server/internal/store"
)

func runDisable2FA(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("disable-2fa", flag.ContinueOnError)
	fs.SetOutput(stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: skin-nexus disable-2fa <email|nickname|uid>")
	}
	ident := strings.TrimSpace(fs.Arg(0))
	if ident == "" {
		return errors.New("empty user identifier")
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
	had, err := st.DisableTOTP(ctx, u.ID)
	if err != nil {
		return fmt.Errorf("clear two-factor state: %w", err)
	}
	if !had {
		fmt.Fprintf(stdout, "two-factor authentication is not enabled for uid %d (%s); nothing changed\n", u.ID, u.Nickname)
		return nil
	}
	_ = st.InsertNotification(ctx, u.ID, store.NotifSecurityTOTPReset, 0, "")
	st.InsertAudit(ctx, 0, "cli_disable_2fa", map[string]any{"uid": u.ID})
	fmt.Fprintf(stdout, "two-factor authentication disabled for uid %d (%s); backup codes cleared\n", u.ID, u.Nickname)
	return nil
}
