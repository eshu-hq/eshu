// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	capabilitycatalog "github.com/eshu-hq/eshu/go/internal/conformance/catalog"
)

func selectedOperations(inventory capabilitycatalog.SurfaceInventory, includePilots bool) ([]string, map[string]Operation, error) {
	routes := NoArgGetRoutes(inventory)
	if len(routes) == 0 {
		return nil, nil, fmt.Errorf("no-arg GET routes: found none in the surface inventory")
	}
	operations := map[string]Operation{}
	if includePilots {
		var err error
		operations, err = PilotOperations(inventory)
		if err != nil {
			return nil, nil, err
		}
		for id := range operations {
			routes = append(routes, id)
		}
		sort.Strings(routes)
	}
	return routes, operations, nil
}

func validateOperationOptions(opts runOptions) error {
	if opts.diagnosticReport != "" && opts.concurrentWorkers == 0 {
		return fmt.Errorf("-diagnostic-client-report requires -concurrent-workers")
	}
	if opts.concurrentWorkers != 0 && (opts.concurrentWorkers < 2 || opts.concurrentWorkers > 16 ||
		opts.concurrentRequests < opts.concurrentWorkers || opts.concurrentRequests > 1000) {
		return fmt.Errorf("concurrent sweep requires 2..16 workers and workers..1000 requests")
	}
	if opts.concurrentReport != "" && opts.concurrentWorkers == 0 {
		return fmt.Errorf("-concurrent-report requires -concurrent-workers")
	}
	if opts.concurrentWorkers != 0 && opts.mcpBaseURL == "" {
		return fmt.Errorf("-concurrent-workers requires -mcp-base-url")
	}
	return nil
}

func pilotFailures(results []RouteLatency, operations map[string]Operation) []string {
	var failures []string
	for _, result := range results {
		if _, selected := operations[result.Route]; selected && (!result.Exercised || result.HardFailed) {
			status := fmt.Sprintf("HTTP %d", result.Status)
			if result.Status == 0 {
				status = "no response"
			}
			failures = append(failures, fmt.Sprintf("pilot operation %s was not successfully exercised (%s)", result.Route, status))
		}
	}
	return failures
}

func runConcurrentPilot(opts runOptions, operations map[string]Operation, budgets RouteBudgets) (runErr error) {
	if opts.concurrentWorkers == 0 {
		return nil
	}
	if len(operations) == 0 {
		return fmt.Errorf("concurrent pilot requires -mcp-base-url")
	}
	var boundary func(string)
	if opts.diagnosticReport != "" {
		capture := opts.statementCapture
		if capture == nil {
			var err error
			capture, err = newDiagnosticStatements(opts.postgresDSN, filepath.Join(filepath.Dir(opts.diagnosticReport), "statements.json"))
			if err != nil {
				return err
			}
		}
		defer func() { runErr = errors.Join(runErr, capture.finish()) }()
		boundary = capture.capture
	}
	concurrent, err := SweepConcurrentOperations(SweepOptions{BaseURL: opts.apiBaseURL, MCPBaseURL: opts.mcpBaseURL, APIKey: opts.apiKey, Timeout: opts.requestTimeout, Diagnostics: opts.diagnostics, DiagnosticBoundary: boundary}, operations, opts.concurrentWorkers, opts.concurrentRequests)
	if err != nil {
		return err
	}
	if err := writeConcurrentReport(opts.concurrentReport, opts, concurrent); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "read-api-latency-gate: concurrent pilot workers=%d requests/operation=%d (unmetered after sequential metered sweep)\n", opts.concurrentWorkers, opts.concurrentRequests)
	for _, result := range concurrent {
		fmt.Fprintf(os.Stderr, "  %s method=%s path=%s p95=%s status=%d exercised=%t hard_failed=%t\n", result.Route, result.Method, result.Path, result.P95, result.Status, result.Exercised, result.HardFailed)
		if err := validateConcurrentPilotResult(result, budgets); err != nil {
			return err
		}
	}
	return nil
}

func validateConcurrentPilotResult(result RouteLatency, budgets RouteBudgets) error {
	if result.PeakInFlight < 2 {
		return fmt.Errorf("concurrent pilot %s lacks observed request overlap", result.Route)
	}
	if !result.Exercised || result.HardFailed || result.Succeeded != result.Requested || len(EvaluateBudgets([]RouteLatency{result}, budgets)) > 0 {
		return fmt.Errorf("concurrent pilot %s failed correctness or latency budget", result.Route)
	}
	return nil
}

// validateRunOptions refuses a flag combination the run cannot honor before it
// touches Postgres, the graph, or the API.
func validateRunOptions(opts runOptions) error {
	if err := ValidateLatencyExemptions(LatencyExemptions); err != nil {
		return fmt.Errorf("latency exemptions: %w", err)
	}
	if opts.postgresDSN == "" {
		return fmt.Errorf("postgres-dsn (or ESHU_POSTGRES_DSN) is required to seed and to meter Postgres work")
	}
	if opts.seedOnly && opts.skipSeed {
		return fmt.Errorf("-seed-only and -skip-seed are mutually exclusive")
	}
	if !opts.skipSeed && opts.winnersFactCount <= 0 {
		return fmt.Errorf("-winners-fact-count must be positive when seeding (a zero count would leave the winners leg sweeping an empty read model)")
	}
	if opts.coverage.scopedTokensFile != "" && opts.coverage.grantedAPIKey == "" {
		return fmt.Errorf("-scoped-tokens-file needs -granted-api-key: the registry grants that key")
	}
	if opts.coverage.scopedTokensFile != "" && opts.skipSeed {
		return fmt.Errorf("-scoped-tokens-file is written by the seed and -skip-seed skips it: drop one of them")
	}
	if err := validateOperationOptions(opts); err != nil {
		return err
	}
	return nil
}
