package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"skin-nexus/server/internal/config"
	"skin-nexus/server/internal/doctor"
)

// runDoctor runs the read-only deployment check. The report is printed first;
// a failing report returns an error so the process exits 1.
func runDoctor(args []string, _ io.Reader, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stdout)
	asJSON := fs.Bool("json", false, "print the report as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	opts := doctor.Options{WebDist: spaDistDir, UnknownEnv: config.UnknownEnv()}
	if cfg, err := config.Load(); err != nil {
		opts.ConfigErr = err
	} else {
		opts.Config = cfg
	}
	rep := doctor.Run(context.Background(), opts)
	if *asJSON {
		if err := doctor.WriteJSON(stdout, rep); err != nil {
			return err
		}
	} else {
		doctor.WriteText(stdout, rep)
	}
	if rep.Failed() {
		return errors.New("one or more checks failed")
	}
	return nil
}
