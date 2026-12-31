// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"time"
)

// Correlation DSL cell names in canonical execution order.
const (
	CellSchemaValidation    = "schema-validation"
	CellPositiveAdmission   = "positive-admission"
	CellNegativeSuppression = "negative-suppression"
	CellAmbiguousAbstention = "ambiguous-abstention"
	CellDeterminism         = "determinism"
	CellRetractionLifecycle = "retraction-lifecycle"
)

var correlationDSLCells = []string{
	CellSchemaValidation,
	CellPositiveAdmission,
	CellNegativeSuppression,
	CellAmbiguousAbstention,
	CellDeterminism,
	CellRetractionLifecycle,
}

const (
	correlationDSLSuite           = "correlation-dsl"
	correlationDSLDeterminismSeed = uint64(13748)
	correlationDSLShuffleCount    = 8
	mutantOrderSensitiveDigest    = "order-sensitive-digest"
)

// CorrelationDSLOptions configures RunCorrelationDSL.
type CorrelationDSLOptions struct {
	RepoRoot     string
	CorpusDir    string
	PackPath     string
	FixturesPath string
	Shard        Shard
	mutant       string
}

// CorrelationDSLCells returns the ordered cell list for shard. When shard is
// unset, all six cells are returned. When shard is set, cells are partitioned
// round-robin with no implicit baseline.
func CorrelationDSLCells(shard Shard) []string {
	if !shard.IsSet() {
		out := make([]string, len(correlationDSLCells))
		copy(out, correlationDSLCells)
		return out
	}
	out := make([]string, 0, (len(correlationDSLCells)+shard.Total-1)/shard.Total)
	for i, cell := range correlationDSLCells {
		if i%shard.Total == shard.Index-1 {
			out = append(out, cell)
		}
	}
	return out
}

// RunCorrelationDSL executes the Docker-free correlation-pack/v1 conformance
// suite: schema validation, positive admission, negative suppression,
// ambiguous abstention, permutation determinism, and retraction lifecycle.
func RunCorrelationDSL(_ context.Context, opts CorrelationDSLOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	report := SuiteReport{Suite: correlationDSLSuite}

	if opts.FixturesPath != "" && opts.PackPath == "" {
		report.Add(CheckResult{
			Name:       CellSchemaValidation,
			Status:     StatusFailed,
			DurationMs: time.Since(suiteStart).Milliseconds(),
			Error:      "-fixtures requires -pack",
		})
		report.Finalize(suiteStart)
		return report, fmt.Errorf("correlation-dsl conformance failed: -fixtures requires -pack")
	}

	loaded, err := loadCorrelationDSLRun(opts)
	if err != nil {
		report.Add(CheckResult{
			Name:       CellSchemaValidation,
			Status:     StatusFailed,
			DurationMs: time.Since(suiteStart).Milliseconds(),
			Error:      err.Error(),
		})
		report.Finalize(suiteStart)
		return report, fmt.Errorf("correlation-dsl conformance failed: %w", err)
	}

	cells := CorrelationDSLCells(opts.Shard)
	if len(cells) == 0 {
		report.Finalize(suiteStart)
		return report, fmt.Errorf("correlation-dsl shard selected zero cells")
	}
	for _, cell := range cells {
		report.Add(runCorrelationDSLCell(cell, loaded, opts))
	}

	report.Finalize(suiteStart)
	if !report.Passed() {
		return report, fmt.Errorf("correlation-dsl conformance failed (%d check(s) failed)", failedCount(report))
	}
	return report, nil
}

func runCorrelationDSLCell(cell string, loaded *correlationDSLRun, opts CorrelationDSLOptions) CheckResult {
	start := time.Now()
	var (
		detail string
		err    error
	)
	switch cell {
	case CellSchemaValidation:
		detail, err = checkSchemaValidation(loaded)
	case CellPositiveAdmission:
		detail, err = checkPositiveAdmission(loaded)
	case CellNegativeSuppression:
		detail, err = checkNegativeSuppression(loaded)
	case CellAmbiguousAbstention:
		detail, err = checkAmbiguousAbstention(loaded)
	case CellDeterminism:
		detail, err = checkDeterminism(loaded, opts.mutant)
	case CellRetractionLifecycle:
		detail, err = checkRetractionLifecycle(loaded)
	default:
		err = fmt.Errorf("unknown correlation-dsl cell %q", cell)
	}
	result := CheckResult{
		Name:       cell,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     detail,
	}
	if err != nil {
		result.Status = StatusFailed
		result.Error = err.Error()
		return result
	}
	result.Status = StatusPassed
	return result
}
