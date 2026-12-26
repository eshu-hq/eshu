// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command golden-corpus-gate is the assertion core of the B-7 golden
// end-to-end corpus gate (issue #3800). Given a Postgres DSN, a graph backend,
// and a running eshu-api, it diffs a live pipeline run against the B-12 golden
// snapshot (testdata/golden/e2e-20repo-snapshot.json) and asserts the four B-7
// acceptance buckets:
//
//	(a) drains  — fact_work_items residual and shared_projection_intents
//	              nonterminal rows both reach their snapshot bound. The
//	              shared_projection_intents check is the B-13 (#3859) gate:
//	              fact_work_items == 0 alone misses held projection intents.
//	(b) graph   — required correlations exist (rc-1 deployable-unit, rc-3
//	              DEPENDS_ON, ...); in the full 20-repo mode
//	              (-graph-required-only=false) the node/edge counts are asserted
//	              as required against the snapshot tolerances (#3866).
//	(c) query   — canonical HTTP responses carry their required shape.
//	(d) timing  — pipeline wall time stays within a budget multiplier.
//
// The orchestration that runs the pipeline (bootstrap, cassette collectors,
// reducer drain) lives in scripts/verify-golden-corpus-gate.sh; this command is
// the typed, unit-tested assertion step that script invokes.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	resultshape "github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "golden-corpus-gate:", err)
		os.Exit(1)
	}
}

type options struct {
	snapshotPath                string
	phase                       string
	apiBaseURL                  string
	mcpBaseURL                  string
	mcpResultShape              string
	demoManifestPath            string
	drainTimeout                time.Duration
	drainPoll                   time.Duration
	budgetSeconds               float64
	budgetMultiplier            float64
	elapsedSeconds              float64
	graphRequiredOnly           bool
	requiredCorrelations        string
	requiredNodeLabels          string
	drainAdvisoryDomains        string
	requirePopulatedDomains     string
	drainAllowReadinessDeferred bool
	phaseTimingsPath            string
	phaseBaselinePath           string
	phaseRegressionBand         float64
	phaseRegressionAdvisory     bool
	printLocalBackendRepoPath   string
	localBackendScopeID         string
	printPersistedAggregates    bool
	diffLeft                    string
	diffRight                   string
	diffAllowlist               string
	diffLeft2                   string
	diffRight2                  string
	diffExecutionsAdvisoryMax   int
	coverageManifest            string
	coverageDirs                string
	// deltaReaderStage and deltaReaderIgnoreExpectedFailures drive the
	// opt-in delta-readers phase (#10022).
	deltaReaderStage                  string
	deltaReaderIgnoreExpectedFailures bool
}

func parseFlags(args []string) (options, error) {
	fs := flag.NewFlagSet("golden-corpus-gate", flag.ContinueOnError)
	var o options
	fs.StringVar(&o.snapshotPath, "snapshot", "testdata/golden/e2e-20repo-snapshot.json", "path to the B-12 golden snapshot")
	fs.StringVar(&o.phase, "phase", "all", "comma-separated phases to run: drains,graph,query,timing,demo-answers,delta-union,delta-readers,backend-diff,statement-coverage,writer-coverage,all (backend-diff, statement-coverage, and writer-coverage are opt-in and excluded from all: they need capture directories, #6782, #6783, #7212; delta-readers is opt-in because it needs the delta fixture repository, #10022)")
	fs.StringVar(&o.demoManifestPath, "demo-manifest", "specs/demo-first-answers.v1.yaml", "path to the demo-first-answers manifest asserted live by the demo-answers phase (#4776)")
	fs.StringVar(&o.apiBaseURL, "api-base-url", "http://localhost:8080", "base URL of a running eshu-api satellite or eshu-core-api for query truth (same read surface; flag overrides the default)")
	fs.StringVar(&o.mcpBaseURL, "mcp-base-url", "", "base URL of a running eshu-mcp-server (http transport); when set, the query phase also asserts the snapshot's MCP tool query shapes live (#3866)")
	fs.StringVar(&o.mcpResultShape, "mcp-result-shape", "", "MCP tools/call result shape to ask for with ?shape= on the JSON-RPC endpoint: dual or structured (#8800); empty leaves the server default, so the gate can prove the structured-first reader path against the same server")
	fs.DurationVar(&o.drainTimeout, "drain-timeout", 10*time.Minute, "max time to wait for queues to drain")
	fs.DurationVar(&o.drainPoll, "drain-poll", 2*time.Second, "interval between drain polls")
	fs.Float64Var(&o.budgetSeconds, "budget-seconds", 0, "baseline pipeline wall-time budget in seconds (0 disables timing)")
	fs.Float64Var(&o.budgetMultiplier, "budget-multiplier", 2.0, "allowed multiple of the baseline budget")
	fs.Float64Var(&o.elapsedSeconds, "elapsed-seconds", 0, "observed pipeline wall time in seconds (from the orchestrator)")
	fs.BoolVar(&o.graphRequiredOnly, "graph-required-only", true, "assert only corpus-size-independent correlations/nodes; when false (full 20-repo corpus) the node/edge count tolerances are asserted as required")
	fs.StringVar(&o.requiredCorrelations, "required-correlations", "", "correlation IDs that fail the gate; others are advisory. \"all\" blocks every ID in the snapshot's own required_correlations (#4596, single-sourced); a comma-separated list blocks exactly those IDs; empty (default) blocks none")
	fs.StringVar(&o.requiredNodeLabels, "required-node-labels", "Repository", "comma-separated node labels that must each have >=1 node (graph-populated smoke check)")
	fs.StringVar(&o.drainAdvisoryDomains, "drain-advisory-domains", "", "comma-separated shared_projection_intents domains whose nonterminal rows are advisory, not blocking")
	fs.StringVar(&o.requirePopulatedDomains, "require-populated-domains", "", "comma-separated shared_projection_intents domains the reducer must be observed to emit before a drain is accepted (guards against draining an unreduced pipeline)")
	fs.BoolVar(&o.drainAllowReadinessDeferred, "drain-allow-readiness-deferred", false, "pre-maintenance quiescence mode (#6184): pass when no live, dead-letter, or failed fact rows, no pending completion events, and no nonterminal shared intents outside repo_dependency remain, reporting readiness-deferred rows and repo_dependency intents instead of blocking on them (#6747). Post-maintenance drains must stay strict")
	fs.StringVar(&o.phaseTimingsPath, "phase-timings-file", "", "path to the observed per-phase phase-timings.json emitted by the orchestrator; when set, the timing phase also runs the B-11 macro per-phase regression check")
	fs.StringVar(&o.phaseBaselinePath, "phase-baseline-file", "testdata/golden/e2e-baseline.json", "path to the committed B-11 per-phase baseline (used with -phase-timings-file)")
	fs.Float64Var(&o.phaseRegressionBand, "phase-regression-band", 0, "override the baseline's regression band (0 = use the band in the baseline file)")
	fs.BoolVar(&o.phaseRegressionAdvisory, "phase-regression-advisory", false, "downgrade per-phase regression findings to advisory (use on shared CI runners whose hardware variance exceeds the band; the committed baseline is captured on the controlled validation host)")
	fs.StringVar(&o.printLocalBackendRepoPath, "print-local-backend-scope-id", "", "compute-and-print mode (issue #5594): given the terraform_local_backend_demo fixture repo's real, run-time git-checkout absolute path (the repository fact's local_path), print the state_snapshot:local:<hash> scope_id a bare backend \"local\" {} block at repo root would resolve to, then exit 0 without running any phase. A BackendLocal locator is an absolute path derived from that run-time checkout root, unlike every other backend kind, so the snapshot cannot pin it as a literal string; the orchestrator resolves it after bootstrap-index and feeds it back via -local-backend-scope-id.")
	fs.StringVar(&o.localBackendScopeID, "local-backend-scope-id", "", "the real, run-time computed scope_id for the terraform_local_backend_demo fixture (from -print-local-backend-scope-id), substituted into the snapshot's $LOCAL_BACKEND_SCOPE_ID$ sentinel before the query phase runs. Empty (default) leaves the snapshot unchanged.")
	fs.BoolVar(&o.printPersistedAggregates, "print-persisted-aggregate-counts", false, "read and print strict JSON aggregate counts directly from persisted graph nodes, then exit without calling API or MCP surfaces")
	fs.StringVar(&o.diffLeft, "diff-left", "", "directory of differential capture recordings for the left backend run (nornicdb side of the #6782 comparison)")
	fs.StringVar(&o.diffRight, "diff-right", "", "directory of differential capture recordings for the right backend run (neo4j side of the #6782 comparison)")
	fs.StringVar(&o.diffAllowlist, "diff-allowlist", "", "path to a backend-divergence allowlist YAML excusing known NornicDB-vs-Neo4j divergences (#6782); required when -phase=backend-diff is run")
	fs.StringVar(&o.diffLeft2, "diff-left2", "", "second-pairing nornicdb capture directory for multi-leg quorum mode (#6782): with -diff-right2, the gate fails only on divergences reproducing across both pairings")
	fs.StringVar(&o.diffRight2, "diff-right2", "", "second-pairing neo4j capture directory for multi-leg quorum mode (#6782): with -diff-left2, the gate fails only on divergences reproducing across both pairings")
	fs.IntVar(&o.diffExecutionsAdvisoryMax, "diff-executions-advisory-max", 0, "quorum mode only (#6941): ceiling on the reproduced advisory divergence total (scheduling-noise execution counts or row totals with agreeing results, plus reproduced transient-read and tie-order exclusions); above it the gate adds a required failing nornicdb_vs_neo4j_executions_ceiling finding instead of leaving the total unbounded. 0 (default) disables the ceiling; the existing nornicdb_vs_neo4j_executions advisory finding is unchanged either way")
	fs.StringVar(&o.coverageManifest, "coverage-manifest", "go/internal/backendconformance/statementmanifest/testdata/statement-builders.yaml", "path to the checked-in statement builders manifest joined against capture recordings (#6783)")
	fs.StringVar(&o.coverageDirs, "coverage-dirs", "", "comma-separated directories of differential capture recordings to cover, one per leg (recordings merge by backend); read by the statement-coverage and writer-coverage phases")
	fs.StringVar(&o.deltaReaderStage, "delta-reader-stage", "delta", "delta-readers phase stage (#10022): full asserts every graph.delta_reader_assertions edge on the fixture's base full generation; delta asserts them after the delta generation is active")
	fs.BoolVar(&o.deltaReaderIgnoreExpectedFailures, "delta-reader-ignore-expected-failures", false, "delta-readers phase (#10022): treat every edge as plainly required, ignoring expected_failure markers, to capture the RED of the open delta-reader defects")
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	// The server trims the shape before parsing, so a padded env value (the
	// driver script forwards GATE_MCP_RESULT_SHAPE verbatim) must pass here too,
	// and the trimmed value is what goes on the request URL.
	// A non-empty value is canonicalized to the shape name Parse returns. An
	// empty value stays empty: Parse("") is Dual, but "no shape asked" must
	// leave the URL bare so the server default applies.
	o.mcpResultShape = strings.TrimSpace(o.mcpResultShape)
	mode, err := resultshape.Parse(o.mcpResultShape)
	if err != nil {
		return options{}, fmt.Errorf("-mcp-result-shape: %w", err)
	}
	if o.mcpResultShape != "" {
		o.mcpResultShape = string(mode)
	}
	if o.diffExecutionsAdvisoryMax < 0 {
		return options{}, fmt.Errorf("-diff-executions-advisory-max must be >= 0 (0 disables the ceiling), got %d", o.diffExecutionsAdvisoryMax)
	}
	return o, nil
}
