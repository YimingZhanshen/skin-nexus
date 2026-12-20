package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"skin-nexus/server/internal/migrate"
)

// cliCommand is one row of the subcommand table. Every command takes the same
// shape so tests can drive it with a string stdin and captured writers.
type cliCommand struct {
	name    string
	summary string
	run     func(args []string, stdin io.Reader, stdout, stderr io.Writer) error
}

func cliCommands() []cliCommand {
	return []cliCommand{
		{name: "doctor", summary: "read-only check: config, database, migrations, directories, assets, keys, mail, plugins", run: runDoctor},
		{name: "migrate", summary: "apply the SQL schema tree", run: func(args []string, _ io.Reader, stdout, _ io.Writer) error {
			return migrate.RunCLI(args, stdout)
		}},
		{name: "set-password", summary: "reset a user's password (new password on stdin); revokes every session and token", run: runSetPassword},
		{name: "disable-2fa", summary: "clear a user's two-factor enrollment and backup codes (lockout escape hatch)", run: runDisable2FA},
		{name: "disable-captcha", summary: "turn the CAPTCHA requirement off (escape hatch when the provider or keys fail)", run: runDisableCaptcha},
		{name: "clear-custom-code", summary: "clear the custom CSS / JS / head HTML injected into every page", run: runClearCustomCode},
		{name: "maintenance", summary: "view or switch maintenance mode: maintenance [on|off|status]", run: runMaintenance},
		{name: "backup", summary: "write a consistent SQLite snapshot now (pre-migrate snapshots are automatic)", run: runBackup},
		{name: "fsck", summary: "audit the texture store against the database", run: func(args []string, _ io.Reader, stdout, _ io.Writer) error {
			return runFSCK(args, stdout)
		}},
		{name: "redetect-models", summary: "re-probe and report stored skin models", run: func(args []string, _ io.Reader, stdout, _ io.Writer) error {
			return runRedetectModels(args, stdout)
		}},
		{name: "verify-proxy", summary: "run the proxy client-IP verification listener", run: func(args []string, _ io.Reader, _, _ io.Writer) error {
			return runVerifyProxy(context.Background(), args)
		}},
		{name: "version", summary: "print the version", run: runVersion},
	}
}

func runVersion(_ []string, _ io.Reader, stdout, _ io.Writer) error {
	fmt.Fprintln(stdout, "skin-nexus", version)
	return nil
}

func printUsage(w io.Writer) {
	cmds := cliCommands()
	width := 0
	for _, c := range cmds {
		if len(c.name) > width {
			width = len(c.name)
		}
	}
	fmt.Fprintf(w, "skin-nexus %s — Minecraft skin site and Yggdrasil server\n\n", version)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  skin-nexus                     start the HTTP server")
	fmt.Fprintln(w, "  skin-nexus <command> [flags]   run an operations command")
	fmt.Fprintln(w, "  skin-nexus help                show this help")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, c := range cmds {
		fmt.Fprintf(w, "  %-*s  %s\n", width, c.name, c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run `skin-nexus <command> -h` for the flags of one command.")
}

// runCLI dispatches the subcommand table. handled=false means no subcommand was
// given and main should start the server. An unknown first argument prints the
// usage on stderr and returns exit code 2 — a typo must not boot a server.
func runCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 {
		return 0, false
	}
	name := args[0]
	switch name {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0, true
	}
	for _, c := range cliCommands() {
		if c.name != name {
			continue
		}
		err := c.run(args[1:], stdin, stdout, stderr)
		if err == nil || errors.Is(err, flag.ErrHelp) {
			// On ErrHelp the command's FlagSet already printed its usage.
			return 0, true
		}
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		var ee *exitError
		if errors.As(err, &ee) {
			return ee.code, true
		}
		return 1, true
	}
	fmt.Fprintf(stderr, "skin-nexus: unknown command %q\n\n", args[0])
	printUsage(stderr)
	return 2, true
}

// exitError finishes a command with a chosen exit status (2 = usage-style
// refusal such as backup on a non-SQLite engine) after the usual message.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }
