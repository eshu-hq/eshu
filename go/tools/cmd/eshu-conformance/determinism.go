// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func runDeterminismCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("eshu-conformance determinism", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		workersRaw    string
		projects      int
		resources     int
		seed          uint64
		contention    bool
		deadLetters   bool
		teeth         bool
		noDocker      bool
		postgresDSN   string
		neo4jURI      string
		neo4jUser     string
		neo4jPassword string
		neo4jDatabase string
		drainTimeout  time.Duration
		keep          bool
		asJSON        bool
	)

	fs.StringVar(&workersRaw, "workers", "1,2,4", "comma-separated worker counts to compare")
	fs.IntVar(&projects, "projects", 8, "number of synthetic GCP project scopes")
	fs.IntVar(&resources, "resources", 64, "number of cloud resources per scope")
	fs.Uint64Var(&seed, "seed", 4580, "deterministic generator seed")
	fs.BoolVar(&contention, "contention", false, "also drive overlapping-scope contention workload")
	fs.BoolVar(&deadLetters, "dead-letters", true, "also verify identical dead-letter sets across worker counts")
	fs.BoolVar(&teeth, "teeth", false, "build reducer with injected non-idempotence and assert mismatch detection")
	fs.BoolVar(&noDocker, "no-docker", false, "use externally managed Postgres and Neo4j instead of Docker")
	fs.StringVar(&postgresDSN, "postgres-dsn", "", "Postgres DSN (required with -no-docker)")
	fs.StringVar(&neo4jURI, "neo4j-uri", "", "Neo4j Bolt URI (required with -no-docker)")
	fs.StringVar(&neo4jUser, "neo4j-user", "neo4j", "Neo4j username (used with -no-docker)")
	fs.StringVar(&neo4jPassword, "neo4j-password", "change-me", "Neo4j password (used with -no-docker)")
	fs.StringVar(&neo4jDatabase, "neo4j-database", "neo4j", "Neo4j database name (used with -no-docker)")
	fs.DurationVar(&drainTimeout, "drain-timeout", 3*time.Minute, "maximum wait for queue drain per cell")
	fs.BoolVar(&keep, "keep", false, "keep containers and scratch files on exit for inspection")
	fs.BoolVar(&asJSON, "json", false, "emit structured JSON report")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse determinism flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	workers, err := parseWorkerList(workersRaw)
	if err != nil {
		return err
	}

	progress := stderr
	if asJSON {
		progress = io.Discard
	}
	report, runErr := runner.RunDeterminism(ctx, runner.DeterminismOptions{
		Workers:       workers,
		Projects:      projects,
		Resources:     resources,
		Seed:          seed,
		Contention:    contention,
		DeadLetters:   deadLetters,
		Teeth:         teeth,
		NoDocker:      noDocker,
		PostgresDSN:   postgresDSN,
		Neo4jURI:      neo4jURI,
		Neo4jUser:     neo4jUser,
		Neo4jPassword: neo4jPassword,
		Neo4jDatabase: neo4jDatabase,
		DrainTimeout:  drainTimeout,
		Keep:          keep,
		Progress:      progress,
	})
	if len(report.Checks) > 0 {
		if err := renderReport(stdout, report, asJSON); err != nil {
			return err
		}
	}
	return runErr
}

func parseWorkerList(raw string) ([]int, error) {
	parts := strings.Split(raw, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		n, err := strconv.Atoi(trimmed)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid -workers entry %q: must be a positive integer", trimmed)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("-workers must list at least one positive worker count")
	}
	return out, nil
}
