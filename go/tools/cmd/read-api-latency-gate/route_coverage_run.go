// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/latencygate"
)

// RouteCoverageOptions configures the live half of the route coverage sweep.
type RouteCoverageOptions struct {
	// BaseURL is the API origin the coverage requests go to; MetricsURL is the
	// Prometheus endpoint of the process that serves them, which records the
	// read-route counter.
	BaseURL, MetricsURL string
	// APIKey is the gate's own key; GrantedAPIKey is a key whose principal holds a repository
	// grant, for the supports_grant request. Empty fails the run: a label with no request is
	// not covered.
	APIKey, GrantedAPIKey string
	Iterations, Runs      int
	Timeout               time.Duration
	Meter                 WorkMeter
	Context               context.Context
	// Rows overrides the declared requests; nil uses routeCoverageRows.
	Rows []routeCoverageRow
	// BeforeRoute runs before each request's counter scrape and warmup, as
	// SweepOptions.BeforeRoute does for the generic sweep.
	BeforeRoute func(ctx context.Context) error
}

// SweepRouteCoverage runs each declared request through the metered sweep, one at a time, and
// scrapes the read-route counter before and after it. It returns one RouteLatency per request (its
// own latency and work row) and every coverage problem found; a non-empty problem list fails the
// gate. It also asserts the legacy route did not rise over the whole sweep.
func SweepRouteCoverage(opts RouteCoverageOptions) ([]RouteLatency, []string, error) {
	rows := opts.Rows
	if rows == nil {
		rows = routeCoverageRows()
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Iterations < 1 {
		return nil, nil, fmt.Errorf("route coverage sweep: iterations must be at least 1, got %d", opts.Iterations)
	}
	runs := opts.Runs
	if runs < 1 {
		runs = 1
	}
	client := newSweepHTTPClient(opts.Timeout)
	defer client.CloseIdleConnections()
	var problems []string
	results := make([]RouteLatency, 0, len(rows))

	sweepStart, err := scrapeRouteCounter(ctx, client, opts.MetricsURL)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		key := opts.APIKey
		if row.Caller == callerGranted {
			key = opts.GrantedAPIKey
			if key == "" {
				problems = append(problems, fmt.Sprintf("%s: no granted API key (pass -granted-api-key): the supports_grant label cannot be reached without a caller that holds a grant", row.Name))
				continue
			}
		}
		if opts.BeforeRoute != nil {
			if err := opts.BeforeRoute(ctx); err != nil {
				return nil, nil, fmt.Errorf("route coverage %s: %w", row.Name, err)
			}
		}
		before, err := scrapeRouteCounter(ctx, client, opts.MetricsURL)
		if err != nil {
			return nil, nil, err
		}
		result, err := sweepRoute(ctx, client, row.Name, opts.BaseURL+row.Path, key, opts.Iterations, runs, opts.Meter, row.operation(), nil)
		if err != nil {
			return nil, nil, err
		}
		after, err := scrapeRouteCounter(ctx, client, opts.MetricsURL)
		if err != nil {
			return nil, nil, err
		}
		result.Method, result.Path = http.MethodGet, row.Path
		results = append(results, result)
		if !result.Exercised || result.HardFailed {
			problems = append(problems, fmt.Sprintf("%s: the request was not served (status %d): the label cannot be observed", row.Name, result.Status))
			continue
		}
		problems = append(problems, routeRiseProblems(row.Name, before, after, row.Declared)...)
	}
	sweepEnd, err := scrapeRouteCounter(ctx, client, opts.MetricsURL)
	if err != nil {
		return nil, nil, err
	}
	problems = append(problems, legacyRouteProblems(sweepStart, sweepEnd)...)
	return results, problems, nil
}

// sweepWithCoverage runs the generic route sweep and, when a metrics URL is set, the route coverage
// sweep after it: the read-route counter is read before the generic sweep so the legacy label can be
// held flat over the whole run, the coverage requests append their own latency and work rows, and the
// problems (an unreached label, an undeclared rise, a missing granted key, a legacy rise) come back
// for the gate to fail on. With no metrics URL it is the generic sweep alone.
func sweepWithCoverage(ctx context.Context, opts runOptions, meter WorkMeter, routes []string, operations map[string]Operation) ([]RouteLatency, []string, error) {
	var BeforeRoute func(context.Context) error
	if opts.winnersRead {
		keeper, closeKeeper, err := latencygate.WinnersKeeperOpener(ctx, opts.postgresDSN, os.Stderr)
		if err != nil {
			return nil, nil, err
		}
		defer closeKeeper()
		BeforeRoute = keeper.BeforeRoute
	}
	metricsClient := newSweepHTTPClient(opts.requestTimeout)
	defer metricsClient.CloseIdleConnections()
	var start map[string]float64
	if opts.coverage.metricsURL != "" {
		var err error
		if start, err = scrapeRouteCounter(ctx, metricsClient, opts.coverage.metricsURL); err != nil {
			return nil, nil, err
		}
	}
	results, err := SweepRoutes(SweepOptions{
		BaseURL:     opts.apiBaseURL,
		MCPBaseURL:  opts.mcpBaseURL,
		Operations:  operations,
		APIKey:      opts.apiKey,
		Routes:      routes,
		QueryArgs:   RouteQueryArgs,
		Iterations:  opts.iterations,
		Runs:        opts.runs,
		Timeout:     opts.requestTimeout,
		Meter:       meter,
		Context:     ctx,
		Diagnostics: opts.diagnostics,
		BeforeRoute: BeforeRoute,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("sweep routes: %w", err)
	}
	if opts.coverage.metricsURL == "" {
		return results, nil, nil
	}
	covered, problems, err := SweepRouteCoverage(RouteCoverageOptions{
		BaseURL: opts.apiBaseURL, MetricsURL: opts.coverage.metricsURL, APIKey: opts.apiKey, GrantedAPIKey: opts.coverage.grantedAPIKey,
		Iterations: opts.iterations, Runs: opts.runs, Timeout: opts.requestTimeout, Meter: meter, Context: ctx,
		BeforeRoute: BeforeRoute,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("route coverage sweep: %w", err)
	}
	end, err := scrapeRouteCounter(ctx, metricsClient, opts.coverage.metricsURL)
	if err != nil {
		return nil, nil, err
	}
	return append(results, covered...), append(problems, legacyRouteProblems(start, end)...), nil
}

// coverageFailures prints each coverage problem and returns it as a gate failure.
func coverageFailures(w io.Writer, problems []string) []string {
	failures := make([]string, 0, len(problems))
	for _, problem := range problems {
		_, _ = fmt.Fprintf(w, "read-api-latency-gate: route coverage: %s\n", problem)
		failures = append(failures, "route coverage: "+problem)
	}
	return failures
}

// coverageFlags are the flags of the route coverage stage, registered on the default flag set.
type coverageFlags struct{ metricsURL, grantedAPIKey, scopedTokensFile *string }

// coverageSettings are their parsed values: the stage runs only when metricsURL is set, and the
// seed writes the granted caller's registry only when scopedTokensFile is set.
type coverageSettings struct{ metricsURL, grantedAPIKey, scopedTokensFile string }

func registerCoverageFlags() coverageFlags {
	return coverageFlags{
		metricsURL:       flag.String("metrics-url", os.Getenv("READ_API_LATENCY_GATE_METRICS_URL"), "the Prometheus endpoint of the process that serves the impact reads; when set the sweep also runs the impact route coverage (#10880 PR-C2 n)"),
		grantedAPIKey:    flag.String("granted-api-key", os.Getenv("READ_API_LATENCY_GATE_GRANTED_API_KEY"), "bearer token of a principal holding a repository grant, for the supports_grant coverage request"),
		scopedTokensFile: flag.String("scoped-tokens-file", "", "when seeding, write a scoped-token registry granting -granted-api-key the coverage corpus repository; the API processes read it through ESHU_SCOPED_TOKENS_FILE (#11801)"),
	}
}

func (f coverageFlags) settings() coverageSettings {
	return coverageSettings{metricsURL: *f.metricsURL, grantedAPIKey: *f.grantedAPIKey, scopedTokensFile: *f.scopedTokensFile}
}

// writeCoverageCaller writes the granted caller's scoped-token registry when the run names one.
// It runs with the seed, before the API processes start and load the file.
func writeCoverageCaller(settings coverageSettings) error {
	if settings.scopedTokensFile == "" {
		return nil
	}
	if err := WriteGrantedTokenRegistry(settings.scopedTokensFile, settings.grantedAPIKey); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "read-api-latency-gate: wrote the granted coverage caller's scoped-token registry (grant %s)\n", coverageGrantedRepositoryID)
	return nil
}

// The granted caller of the route coverage sweep (#11801). The supports_grant label is reached
// only by a caller whose token carries a repository or scope grant; the gate's own key is a
// shared admin key and reads every scope. The seed writes a scoped-token registry
// (ESHU_SCOPED_TOKENS_FILE, read by go/internal/scopedtoken) that grants the gate's granted key
// the repository of the coverage corpus, so the gate owns the caller instead of depending on an
// operator-supplied key.
const (
	// coverageGrantedRepositoryID is the repository_id of winners seed group 0, the group every
	// coverage request names (see winnersFindingPayload), so the granted read is not empty.
	coverageGrantedRepositoryID = "repository:seed-00"
	// grantedTokenTenantID and grantedTokenWorkspaceID bind the granted key to one tenant and
	// workspace, which the registry requires of every entry.
	grantedTokenTenantID    = "read-api-latency-gate" // #nosec G101 -- a tenant name, not a credential
	grantedTokenWorkspaceID = "read-api-latency-gate" // #nosec G101 -- a workspace name, not a credential
)

// grantedTokenRegistry mirrors the version 1 scoped-token registry document that
// scopedtoken.LoadRegistryFromFile reads. The registry type is unexported there, so this file
// writes the same JSON; TestWriteGrantedTokenRegistryResolvesThroughTheProductLoader loads the
// output through the product loader so a format drift fails the test, not the live gate.
type grantedTokenRegistry struct {
	Version int                 `json:"version"`
	Tokens  []grantedTokenEntry `json:"tokens"`
}

type grantedTokenEntry struct {
	TokenSHA256          string   `json:"token_sha256"`
	TenantID             string   `json:"tenant_id"`
	WorkspaceID          string   `json:"workspace_id"`
	SubjectClass         string   `json:"subject_class"`
	AllowedRepositoryIDs []string `json:"allowed_repository_ids"`
}

// WriteGrantedTokenRegistry writes a scoped-token registry at path holding one entry: token,
// stored as its SHA-256 only, granted the coverage corpus repository. The API processes load it
// through ESHU_SCOPED_TOKENS_FILE at startup, so the file must exist before they start.
func WriteGrantedTokenRegistry(path, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("granted token registry: the granted API key is empty")
	}
	sum := sha256.Sum256([]byte(token))
	doc := grantedTokenRegistry{
		Version: 1,
		Tokens: []grantedTokenEntry{{
			TokenSHA256:          hex.EncodeToString(sum[:]),
			TenantID:             grantedTokenTenantID,
			WorkspaceID:          grantedTokenWorkspaceID,
			SubjectClass:         "latency_gate",
			AllowedRepositoryIDs: []string{coverageGrantedRepositoryID},
		}},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode granted token registry: %w", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("write granted token registry %s: %w", path, err)
	}
	return nil
}
