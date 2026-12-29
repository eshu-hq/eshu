// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrDrift is returned when telemetry-coverage verification detects drift
// between the X1 documentation, instruments.go, or newly added stage files.
var ErrDrift = errors.New("telemetry coverage drift detected")

// Run executes the telemetry-coverage static-analysis gate.
func Run(args []string, stdout, stderr io.Writer) error {
	return runWithEnv(args, os.Getenv, stdout, stderr)
}

func runWithEnv(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("telemetry-coverage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoRootFlag := fs.String("repo-root", "", "repository root directory (default: ESHU_TELEMETRY_COVERAGE_REPO_ROOT or checkout root)")
	baseFlag := fs.String("base", "", "git base revision for new-stage detection (default: ESHU_TELEMETRY_COVERAGE_BASE or auto-resolved)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}

	repoRoot, err := resolveRepoRoot(*repoRootFlag, getenv("ESHU_TELEMETRY_COVERAGE_REPO_ROOT"))
	if err != nil {
		return err
	}

	res := resolveBase(
		repoRoot,
		*baseFlag,
		getenv("ESHU_TELEMETRY_COVERAGE_BASE"),
		getenv("GITHUB_EVENT_NAME"),
		getenv("GITHUB_BASE_REF"),
		stdout,
	)
	if res.skipAll {
		return nil
	}

	docFull := filepath.Join(repoRoot, filepath.FromSlash(coverageIndexTarget))
	if !fileExists(docFull) {
		_, _ = fmt.Fprintf(stderr, "verify-telemetry-coverage: %s is missing\n", coverageIndexTarget)
		return fmt.Errorf("%s is missing", coverageIndexTarget)
	}
	instrumentsFull := filepath.Join(repoRoot, filepath.FromSlash(instrumentsRelPath))
	if !fileExists(instrumentsFull) {
		_, _ = fmt.Fprintf(stderr, "verify-telemetry-coverage: %s is missing\n", instrumentsRelPath)
		return fmt.Errorf("%s is missing", instrumentsRelPath)
	}

	docSet, err := collectDocFiles(repoRoot)
	if err != nil {
		return err
	}
	allRows, err := readTableRows(docSet.allFiles)
	if err != nil {
		return err
	}
	docDocumented := extractMetricNames(allRows)
	docRequired := extractMetricNames(telemetryRequiredRows(allRows))

	registeredAnywhere, err := collectRegisteredMetricsAnywhere(repoRoot)
	if err != nil {
		return err
	}
	instrumentsBytes, err := os.ReadFile(instrumentsFull) // #nosec G304 -- repo-confined instruments path
	if err != nil {
		return fmt.Errorf("read %s: %w", instrumentsRelPath, err)
	}
	instrumentsMetrics := collectInstrumentsMetrics(instrumentsBytes)

	newStages, err := addedStageFiles(repoRoot, res.base)
	if err != nil {
		return err
	}

	var findings []string

	partFindings, err := checkPartsLinked(docSet)
	if err != nil {
		return err
	}
	findings = append(findings, partFindings...)

	// (1) Doc references a metric not registered in any Go file.
	for _, metric := range diffSorted(docRequired, registeredAnywhere) {
		findings = append(findings, fmt.Sprintf("  - doc references metric `%s` but no Go file registers it", metric))
	}

	// (2) instruments.go registers a metric not mentioned in the X1 doc set.
	for _, metric := range diffSorted(instrumentsMetrics, docDocumented) {
		findings = append(findings, fmt.Sprintf("  - %s registers `%s` but the X1 doc has no row that mentions it", instrumentsRelPath, metric))
	}

	// (3) New pipeline-stage source file added since base must be covered with a signal.
	findings = append(findings, checkNewStages(repoRoot, allRows, newStages)...)

	// (3b) Every stage-table row must be well-formed and name existing target(s).
	findings = append(findings, checkStageTableRows(repoRoot, allRows)...)

	// (5) Registered synchronous instruments must be referenced outside instruments.go.
	emissionFindings, err := checkSyncInstrumentEmission(repoRoot, instrumentsBytes)
	if err != nil {
		return err
	}
	findings = append(findings, emissionFindings...)

	// (4) Bidirectional histogram bucket boundary agreement.
	bucketFindings, err := checkHistogramBuckets(docSet.allFiles, instrumentsBytes)
	if err != nil {
		return err
	}
	findings = append(findings, bucketFindings...)

	// (6) Machine-readable telemetry registry parity (specs/telemetry-registry.v1.json).
	registryFull := filepath.Join(repoRoot, filepath.FromSlash(registryRelPath))
	if fileExists(registryFull) || dirExists(filepath.Join(repoRoot, "specs")) {
		registryFindings, err := CheckMetricRegistry(repoRoot, registryFull)
		if err != nil {
			return err
		}
		findings = append(findings, registryFindings...)
	}

	if len(findings) > 0 {
		_, _ = fmt.Fprintf(stderr, "verify-telemetry-coverage: telemetry coverage drift detected\n")
		_, _ = fmt.Fprintf(stderr, "\nDrift between %s and %s (base: %s):\n", coverageIndexTarget, instrumentsRelPath, res.base)
		for _, f := range findings {
			_, _ = fmt.Fprintln(stderr, f)
		}
		_, _ = fmt.Fprintf(stderr, "\nFix one of:\n")
		_, _ = fmt.Fprintf(stderr, "  - Add a row to the part linked from %s that names the new stage and metric(s)\n", coverageIndexTarget)
		_, _ = fmt.Fprintf(stderr, "  - Add the missing metric to %s, OR remove it if it is dead code\n", instrumentsRelPath)
		_, _ = fmt.Fprintf(stderr, "  - Replace the metric column with a No-Observability-Change: marker that names\n")
		_, _ = fmt.Fprintf(stderr, "    the existing signal that already covers the stage\n")
		_, _ = fmt.Fprintf(stderr, "  - Fix or remove a doc row that names a file or glob with no matching target\n")
		_, _ = fmt.Fprintf(stderr, "  - Fix a malformed row missing its file/glob, metric, or category column\n")
		_, _ = fmt.Fprintf(stderr, "  - Regenerate %s via (cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --write)\n", registryRelPath)
		_, _ = fmt.Fprintln(stderr, "FIX: apply one of the fixes above to docs/internal/observability/telemetry-coverage*.md, go/internal/telemetry/instruments.go, or specs/telemetry-registry.v1.json, then re-run (cd go/tools && ESHU_TELEMETRY_COVERAGE_BASE=<base> go run ./internal/devcmd/ci-gates telemetry-coverage --repo-root ../..)")
		return ErrDrift
	}

	_, _ = fmt.Fprintf(stdout, "verify-telemetry-coverage: %s and %s agree, no new untracked stages\n", coverageIndexTarget, instrumentsRelPath)
	return nil
}
