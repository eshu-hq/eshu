// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func runLoadCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("eshu-conformance load", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		slotsRaw string
		seed     uint64
		asJSON   bool
	)
	fs.StringVar(&slotsRaw, "slots", "small", "comma-separated scale-lab slots to run (for example smoke,small)")
	fs.Uint64Var(&seed, "seed", 4580, "deterministic generator seed")
	fs.BoolVar(&asJSON, "json", false, "emit structured JSON report")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse load flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	var slots []string
	for _, part := range strings.Split(slotsRaw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			slots = append(slots, s)
		}
	}

	report, runErr := runner.RunLoad(ctx, runner.LoadOptions{
		Slots: slots,
		Seed:  seed,
	})
	if len(report.Checks) > 0 {
		if err := renderReport(stdout, report, asJSON); err != nil {
			return err
		}
	}
	return runErr
}
