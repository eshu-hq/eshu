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

func runCorrelationDSLCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("eshu-conformance correlation-dsl", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		asJSON       bool
		shardRaw     string
		listCells    bool
		packPath     string
		fixturesPath string
	)
	fs.BoolVar(&asJSON, "json", false, "emit structured JSON report")
	fs.StringVar(&shardRaw, "shard", "", "optional shard spec k/n (for example 1/2); omit to run all cells")
	fs.BoolVar(&listCells, "list-cells", false, "print ordered cell names for the run or shard and exit 0")
	fs.StringVar(&packPath, "pack", "", "optional correlation-pack/v1 document; omit to run the bundled corpus")
	fs.StringVar(&fixturesPath, "fixtures", "", "optional companion fixture file or directory for -pack")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse correlation-dsl flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if fixturesPath != "" && packPath == "" {
		return fmt.Errorf("-fixtures requires -pack")
	}

	shard, err := runner.ParseShard(shardRaw)
	if err != nil {
		return err
	}
	if listCells {
		return renderCellList(stdout, runner.CorrelationDSLCells(shard), asJSON)
	}

	report, runErr := runner.RunCorrelationDSL(ctx, runner.CorrelationDSLOptions{
		PackPath:     packPath,
		FixturesPath: fixturesPath,
		Shard:        shard,
	})
	if len(report.Checks) > 0 {
		if err := renderReport(stdout, report, asJSON); err != nil {
			return err
		}
	}
	return runErr
}
