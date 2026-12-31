// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func runFaultInjectionCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("eshu-conformance fault-injection", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		shardRaw      string
		listCells     bool
		seed          uint64
		projects      int
		resources     int
		drainTimeout  time.Duration
		keep          bool
		noDocker      bool
		postgresDSN   string
		neo4jURI      string
		neo4jUser     string
		neo4jPassword string
		neo4jDatabase string
		asJSON        bool
	)

	fs.StringVar(&shardRaw, "shard", "", "optional shard spec k/n (for example 1/4); omit to run all cells")
	fs.BoolVar(&listCells, "list-cells", false, "print ordered cell names for the run or shard and exit 0")
	fs.Uint64Var(&seed, "seed", 4580, "deterministic generator seed")
	fs.IntVar(&projects, "projects", 4, "number of synthetic GCP project scopes")
	fs.IntVar(&resources, "resources", 24, "number of cloud resources per scope")
	fs.DurationVar(&drainTimeout, "drain-timeout", 3*time.Minute, "maximum wait for queue drain per cell")
	fs.BoolVar(&keep, "keep", false, "keep containers and scratch files on exit for inspection")
	fs.BoolVar(&noDocker, "no-docker", false, "use externally managed Postgres and Neo4j instead of Docker")
	fs.StringVar(&postgresDSN, "postgres-dsn", "", "Postgres DSN (required with -no-docker)")
	fs.StringVar(&neo4jURI, "neo4j-uri", "", "Neo4j Bolt URI (required with -no-docker)")
	fs.StringVar(&neo4jUser, "neo4j-user", "neo4j", "Neo4j username (used with -no-docker)")
	fs.StringVar(&neo4jPassword, "neo4j-password", "change-me", "Neo4j password (used with -no-docker)")
	fs.StringVar(&neo4jDatabase, "neo4j-database", "neo4j", "Neo4j database name (used with -no-docker)")
	fs.BoolVar(&asJSON, "json", false, "emit structured JSON output")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse fault-injection flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	shard, err := runner.ParseShard(shardRaw)
	if err != nil {
		return err
	}
	if listCells {
		return renderCellList(stdout, runner.SelectFaultCells(shard), asJSON)
	}

	progress := stderr
	if asJSON {
		progress = io.Discard
	}
	report, runErr := runner.RunFaultInjection(ctx, runner.FaultInjectionOptions{
		Shard:         shard,
		Seed:          seed,
		Projects:      projects,
		Resources:     resources,
		DrainTimeout:  drainTimeout,
		Keep:          keep,
		NoDocker:      noDocker,
		PostgresDSN:   postgresDSN,
		Neo4jURI:      neo4jURI,
		Neo4jUser:     neo4jUser,
		Neo4jPassword: neo4jPassword,
		Neo4jDatabase: neo4jDatabase,
		Progress:      progress,
	})
	if len(report.Checks) > 0 {
		if err := renderReport(stdout, report, asJSON); err != nil {
			return err
		}
	}
	return runErr
}

func renderCellList(w io.Writer, cells []string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"cells": cells}); err != nil {
			return fmt.Errorf("encode cell list JSON: %w", err)
		}
		return nil
	}
	for _, cell := range cells {
		if _, err := fmt.Fprintln(w, cell); err != nil {
			return fmt.Errorf("write cell list: %w", err)
		}
	}
	return nil
}
