// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"regexp"
	"strings"
	"testing"
)

// TestPendingReachabilityLoaderLimitStaysParameterized is the #7596 item-4
// regression guard.
//
// Item 4's leftover from #7579 was whether the loader behaves differently at
// the production LIMIT 100 (measured at LIMIT 10). The drive shim's EXPLAIN
// matrix (custom vs generic plan across LIMIT 10 vs 100) came back identical
// except one const-folded cosmetic line, cost 34.97-34.98 in all four cells:
// LIMIT is plan-neutral here because it is a bound parameter ($1) on a
// statement whose estimated candidate row count sits below both limits, and
// the generic plan after the fifth execution sees the same shape. That only
// holds while the limit stays a bind parameter: interpolating it as a literal
// (LIMIT 10 / LIMIT 100) would bake a per-limit plan and invalidate the
// matrix. This test pins the textual preconditions on the production
// statement: exactly one LIMIT clause, and it is LIMIT $1; the only other
// bind parameter is the verdict epoch ($2), so a forced generic plan still
// covers the whole statement.
//
// The deterministic ORDER BY + LIMIT prefix property (LIMIT 10 returns the
// first 10 rows of LIMIT 100) is already pinned by
// TestCodeReachabilityPendingInputsWatchAllTraversedDomains; this test does
// not repeat it.
func TestPendingReachabilityLoaderLimitStaysParameterized(t *testing.T) {
	query := listPendingCodeReachabilityInputsSQL
	uncommented := regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(query, "")
	if limits := regexp.MustCompile(`(?i)\bLIMIT\b`).FindAllString(uncommented, -1); len(limits) != 1 {
		t.Fatalf("pending reachability query has %d LIMIT clauses, want exactly 1:\n%s", len(limits), query)
	}
	if !strings.Contains(uncommented, "LIMIT $1") {
		t.Fatalf("pending reachability query LIMIT is not the bound batch parameter (LIMIT $1):\n%s", query)
	}
	if regexp.MustCompile(`(?i)\bLIMIT\s+[0-9]`).MatchString(uncommented) {
		t.Fatalf("pending reachability query interpolates a literal LIMIT (plan varies per limit):\n%s", query)
	}
	if regexp.MustCompile(`\$3\b`).MatchString(uncommented) {
		t.Fatalf("pending reachability query gained a third bind parameter (generic-plan scope changed):\n%s", query)
	}
}

// TestPendingReachabilityLoaderProbesEachDomainTip is the #12926 shape guard
// for the per-run completed_at probe. A two-value projection_domain IN list
// under max() cannot read a backward index tip: it visits every completed
// intent of the run, and at the planner's rows=1 estimate it ties with the
// acceptance_lookup_idx heap walk the QA environment picked (867 GB of DataFileRead).
// Each traversed domain therefore gets its own equality max(), which the
// planner turns into a backward LIMIT-1 index-only probe on
// shared_projection_intents_acceptance_completed_idx, and an outer max()
// over the UNION ALL keeps the legacy NULL-ignoring semantics. The probe
// stays inside an aggregate LATERAL subquery so it is evaluated once per
// ready run: a bare GREATEST(subquery, subquery) is flattened into the
// candidate and duplicated into its WHERE, ORDER BY, and SELECT (measured:
// six subplans instead of two).
func TestPendingReachabilityLoaderProbesEachDomainTip(t *testing.T) {
	query := listPendingCodeReachabilityInputsSQL
	start := strings.Index(query, "CROSS JOIN LATERAL (")
	end := strings.Index(query, ") AS latest")
	if start < 0 || end < start {
		t.Fatalf("pending reachability query has no LATERAL latest probe:\n%s", query)
	}
	probe := query[start:end]
	for _, domain := range []string{"code_calls", "inheritance_edges"} {
		want := "AND intent.projection_domain = '" + domain + "'"
		if strings.Count(probe, want) != 1 {
			t.Fatalf("latest probe must hold exactly one equality arm for %s (%q):\n%s", domain, want, probe)
		}
	}
	for _, want := range []string{
		"SELECT max(per_domain.completed_at) AS completed_at",
		"UNION ALL",
		") AS per_domain",
	} {
		if !strings.Contains(probe, want) {
			t.Fatalf("latest probe missing %q:\n%s", want, probe)
		}
	}
	if got := strings.Count(probe, "SELECT max(intent.completed_at) AS completed_at"); got != 2 {
		t.Fatalf("latest probe has %d per-domain max() arms, want 2:\n%s", got, probe)
	}
	if got := strings.Count(probe, "intent.generation_id = ready.generation_id"); got != 2 {
		t.Fatalf("latest probe binds generation_id in %d arms, want 2 (the covering index's fourth key):\n%s", got, probe)
	}
	for _, banned := range []string{"projection_domain IN (", "GREATEST(", "ORDER BY"} {
		if strings.Contains(probe, banned) {
			t.Fatalf("latest probe must not use %q (#12926):\n%s", banned, probe)
		}
	}
}
