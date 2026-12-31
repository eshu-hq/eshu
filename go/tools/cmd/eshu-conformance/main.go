// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	os.Exit(runMain())
}

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(os.Stderr, "eshu-conformance: %v\n", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("subcommand is required (replay, correlation-dsl, determinism, fault-injection, load)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	case "replay":
		return runReplayCommand(ctx, args[1:], stdout, stderr)
	case "correlation-dsl":
		return runCorrelationDSLCommand(ctx, args[1:], stdout, stderr)
	case "determinism":
		return runDeterminismCommand(ctx, args[1:], stdout, stderr)
	case "fault-injection":
		return runFaultInjectionCommand(ctx, args[1:], stdout, stderr)
	case "load":
		return runLoadCommand(ctx, args[1:], stdout, stderr)
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q (expected replay, correlation-dsl, determinism, fault-injection, or load)", args[0])
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `Usage: eshu-conformance <subcommand> [flags]

Subcommands:
  replay            Docker-free fact schema, typed round-trip, offline replay, and correlation-dsl checks
  correlation-dsl   Docker-free correlation-pack/v1 six-cell admission, determinism, and retraction suite
  determinism       Multi-worker Postgres + Neo4j graph and dead-letter determinism matrix
  fault-injection   Consolidated fault-recovery suite across 8 fault classes (shardable)
  load              Performance contract, scale-lab throughput, and permit-pool saturation checks

Run "eshu-conformance <subcommand> -h" for subcommand flags.`)
}
