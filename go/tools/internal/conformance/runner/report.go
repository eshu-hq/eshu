// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import "time"

// CheckStatus represents the outcome of one conformance check or suite.
type CheckStatus string

const (
	// StatusPassed marks a check or suite that satisfied every assertion.
	StatusPassed CheckStatus = "passed"
	// StatusFailed marks a check or suite that violated one or more assertions.
	StatusFailed CheckStatus = "failed"
	// StatusSkipped marks a check that did not run because of configuration.
	StatusSkipped CheckStatus = "skipped"
)

// CheckResult records the outcome of one named verification check.
type CheckResult struct {
	Name       string      `json:"name"`
	Status     CheckStatus `json:"status"`
	DurationMs int64       `json:"duration_ms"`
	Detail     string      `json:"detail,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// SuiteReport aggregates every check executed by one conformance subcommand.
type SuiteReport struct {
	Suite      string        `json:"suite"`
	Status     CheckStatus   `json:"status"`
	DurationMs int64         `json:"duration_ms"`
	Checks     []CheckResult `json:"checks"`
}

// Add appends one check result to the report.
func (r *SuiteReport) Add(c CheckResult) {
	r.Checks = append(r.Checks, c)
}

// Finalize computes the overall suite status and elapsed duration from start.
func (r *SuiteReport) Finalize(start time.Time) {
	r.DurationMs = time.Since(start).Milliseconds()
	if len(r.Checks) == 0 {
		r.Status = StatusFailed
		return
	}
	for _, c := range r.Checks {
		if c.Status == StatusFailed {
			r.Status = StatusFailed
			return
		}
	}
	r.Status = StatusPassed
}

// Passed reports whether the finalized suite passed with zero failed checks.
func (r SuiteReport) Passed() bool {
	return r.Status == StatusPassed
}

// Counts returns passed, failed, and skipped check totals.
func (r SuiteReport) Counts() (passed, failed, skipped int) {
	for _, c := range r.Checks {
		switch c.Status {
		case StatusPassed:
			passed++
		case StatusFailed:
			failed++
		case StatusSkipped:
			skipped++
		}
	}
	return passed, failed, skipped
}
