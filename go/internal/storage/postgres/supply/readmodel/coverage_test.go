// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"strings"
	"testing"
)

// TestScanningAlertCoverageSweepEligibility pins the #12785 fail-closed
// matrix at the predicate level: only an explicit complete,
// whole-generation, zero-quarantine, untruncated verdict may sweep.
func TestScanningAlertCoverageSweepEligibility(t *testing.T) {
	t.Parallel()
	base := ScanningAlertCoverage{
		AlertKind: AlertKindCodeScanning, Provider: "github",
		State: CoverageStateComplete, WholeGeneration: true,
	}
	cases := []struct {
		name   string
		mutate func(*ScanningAlertCoverage)
		want   bool
	}{
		{"proven complete whole generation", func(c *ScanningAlertCoverage) {}, true},
		{"partial generation", func(c *ScanningAlertCoverage) { c.State = CoverageStateIncomplete }, false},
		{"page capped truncated", func(c *ScanningAlertCoverage) { c.Truncated = true }, false},
		{"incomplete reasons present", func(c *ScanningAlertCoverage) { c.IncompleteReasons = []string{"page_cap"} }, false},
		{"unstamped legacy", func(c *ScanningAlertCoverage) { c.State = "" }, false},
		{"quarantined rows present", func(c *ScanningAlertCoverage) { c.QuarantineCount = 1 }, false},
		{"single partition write", func(c *ScanningAlertCoverage) { c.WholeGeneration = false }, false},
		{"missing provider", func(c *ScanningAlertCoverage) { c.Provider = "" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := base
			tc.mutate(&c)
			if got := c.sweepEligible(); got != tc.want {
				t.Fatalf("sweepEligible(%+v) = %v, want %v", c, got, tc.want)
			}
		})
	}
}

// TestNormalizeScanningAlertCoverageRejectsUnknownState proves a coverage
// stamp outside the complete/incomplete vocabulary fails the write instead
// of being silently treated as either.
func TestNormalizeScanningAlertCoverageRejectsUnknownState(t *testing.T) {
	t.Parallel()
	_, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{{
		Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
		Provider: "github", State: "mostly_complete",
	}}, "gen-1")
	if err == nil || !strings.Contains(err.Error(), "mostly_complete") {
		t.Fatalf("error = %v, want it to name the unknown coverage_state", err)
	}
}

// TestSweepPredicateCarriesFenceProof guards the arbiter constraint: the
// sweep must never be a bare generation mismatch — the generation-aware
// fencing predicate and the canonical/legacy split are part of both the
// delete and the retained-count statements.
func TestSweepPredicateCarriesFenceProof(t *testing.T) {
	t.Parallel()
	for _, pred := range []string{sweepPredicate(true, false), sweepPredicate(false, false)} {
		for _, want := range []string{
			"t.generation_id <> $4",
			"coalesce(t.generation_id, '') <> $4",
			`COLLATE "C"`,
			"t.alert_kind = $2",
			"t.provider = $3",
		} {
			if !strings.Contains(pred, want) {
				t.Errorf("sweep predicate missing %q:\n%s", want, pred)
			}
		}
	}
	if !strings.Contains(sweepPredicate(true, false), "LIKE 'repository:%'") || strings.Contains(sweepPredicate(true, false), "NOT LIKE") {
		t.Errorf("canonical sweep must only match canonical rows:\n%s", sweepPredicate(true, false))
	}
	if !strings.Contains(sweepPredicate(false, false), "NOT LIKE 'repository:%'") {
		t.Errorf("legacy count must only match uncanonicalized rows:\n%s", sweepPredicate(false, false))
	}
	if excluded := sweepPredicate(true, true); !strings.Contains(excluded, "NOT EXISTS") || !strings.Contains(excluded, "UNNEST($7::text[], $8::text[])") {
		t.Errorf("excluded sweep must keep the write's own keys:\n%s", excluded)
	}
}
