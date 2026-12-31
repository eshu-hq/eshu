// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func runReplayCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("eshu-conformance replay", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		asJSON       bool
		cassettePath string
		specPath     string
	)
	fs.BoolVar(&asJSON, "json", false, "emit structured JSON report")
	fs.StringVar(&cassettePath, "cassette", "", "optional override path for the offline starter cassette")
	fs.StringVar(&specPath, "spec", "", "optional override path for the offline starter spec")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse replay flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	report, runErr := runner.RunReplay(ctx, runner.ReplayOptions{
		CassettePath: cassettePath,
		SpecPath:     specPath,
	})
	if err := renderReport(stdout, report, asJSON); err != nil {
		return err
	}
	return runErr
}
