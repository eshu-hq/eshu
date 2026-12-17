// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestClaimBatchGatePrecomputeCTEs is the query-shape gate for issue #10565
// step 1 as reduced by #12918: the batch claim computes the readiness gate
// once per claim as the readiness-missing set and reads it through a LEFT
// JOIN in `base`, instead of evaluating a per-row correlated SubPlan for
// every candidate row. The NornicDB projector-drain and semantic-cap
// precomputes are gone, so projector_ok and semantic_ok are constant true.
func TestClaimBatchGatePrecomputeCTEs(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	for _, want := range []string{
		"readiness_missing AS MATERIALIZED (",
		"(readiness_missing.work_item_id IS NULL) AS readiness_ok",
		"true AS projector_ok",
		"true AS semantic_ok",
		"LEFT JOIN readiness_missing",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing precomputed-gate construct %q", want)
		}
	}
	// The per-row correlated gate re-scans must not come back.
	for _, forbidden := range []string{
		"FROM fact_work_items AS projector_work",
		"FROM fact_work_items AS projector_any",
		"FROM fact_work_items AS projector_done",
		"FROM fact_work_items AS semantic_inflight",
		"FROM fact_work_items AS semantic_inflight2",
		"FROM fact_work_items AS semantic_next",
	} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("batch claim query still evaluates per-row correlated gate %q in base", forbidden)
		}
	}
}

// TestClaimBatchGatePrecomputeDerivedFromShippedSources pins the C-4 drift
// guard: the readiness-missing CTE must carry the shipped readiness gate
// predicate (reducerClaimReadinessGateSQL for the CTE's own row alias, with
// the outer NOT EXISTS flipped to EXISTS — the De Morgan inversion), so a
// future gate edit flows into both the sweep and the precomputed set instead
// of silently diverging from it. Comparison is whitespace-normalized because
// the CTE embeds the gate at its own indentation.
func TestClaimBatchGatePrecomputeDerivedFromShippedSources(t *testing.T) {
	t.Parallel()

	precompute := reducerClaimBatchGatePrecomputeCTEs()
	if !strings.Contains(claimReducerWorkBatchQuery, precompute) {
		t.Fatal("batch claim query does not contain reducerClaimBatchGatePrecomputeCTEs() verbatim: " +
			"the precomputed gates must be generated from the same Go source as the shipped query")
	}
	gate := reducerClaimReadinessGateSQL("w", "readiness_req", "readiness_phase")
	if strings.Count(gate, "NOT EXISTS (") != 2 {
		t.Fatalf("shipped readiness gate no longer has the (outer, inner) NOT EXISTS pair: %q", gate)
	}
	flipped := strings.Replace(gate, "NOT EXISTS (", "EXISTS (", 1)
	if !strings.Contains(normClaimGateWS(precompute), normClaimGateWS(flipped)) {
		t.Fatalf("precomputed CTEs do not carry the shipped readiness gate text:\n%s", flipped)
	}
}

func normClaimGateWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// TestClaimBatchBaseExcludesLiveLeases pins the lease filter the fence
// equivalence rests on: `base` pre-filters live leases, so a base row is
// never its own live fence holder. If a future filter change lets
// live-leased rows into `base`, reclaim semantics change silently — this
// assertion must fail loudly first.
func TestClaimBatchBaseExcludesLiveLeases(t *testing.T) {
	t.Parallel()

	base := claimReducerWorkBatchQuery
	for _, want := range []string{
		"AND (claim_until IS NULL OR claim_until <= $1)",
		"AND lock_target.status IN ('pending', 'retrying', 'claimed', 'running')",
		"AND (lock_target.claim_until IS NULL OR lock_target.claim_until <= $1)",
	} {
		if !strings.Contains(base, want) {
			t.Fatalf("batch claim query missing live-lease exclusion %q "+
				"(the fence equivalence relies on it)", want)
		}
	}
}

// TestClaimBatchScanConsolidationPR1Shape pins the surviving #11941 Wave
// 11B-PR1 zero-DDL optimizations in both claimReducerWorkBatchQuery and
// reducerClaimBatchFunnelQuery after #12918 deleted the NornicDB semantic
// precomputes:
//
//  1. Single global claimed/running scan in live_fence_keys feeding
//     reducer_source_inflight, reducer_domain_inflight, source_heads, and
//     candidate (without carrying raw payload JSONB).
//  2. Single narrow active_reducer_work scan feeding readiness_missing and
//     base (synthesizing entity_key-only payload).
func TestClaimBatchScanConsolidationPR1Shape(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		query       string
		wantVisible int
	}{
		{"batch_claim", claimReducerWorkBatchQuery, 3},
		{"batch_funnel", reducerClaimBatchFunnelQuery, 1},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, want := range []string{
				"active_reducer_work AS MATERIALIZED (",
				"jsonb_build_object('entity_key', payload->>'entity_key', 'reason', payload->>'reason') AS payload",
			} {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("%s missing PR1 construct %q", tc.name, want)
				}
			}

			// readiness_missing and base must read active_reducer_work, not re-scan fact_work_items.
			readinessMissing := sqlCTESlice(t, tc.query, "readiness_missing AS MATERIALIZED (", "base AS MATERIALIZED (")
			if !strings.Contains(readinessMissing, "FROM active_reducer_work AS w") {
				t.Fatalf("%s readiness_missing must read active_reducer_work:\n%s", tc.name, readinessMissing)
			}
			if strings.Contains(readinessMissing, "FROM fact_work_items") {
				t.Fatalf("%s readiness_missing still scans fact_work_items:\n%s", tc.name, readinessMissing)
			}
			baseSection := sqlCTESlice(t, tc.query, "base AS MATERIALIZED (", "reps_ranked AS MATERIALIZED (")
			if !strings.Contains(baseSection, "FROM active_reducer_work\n") {
				t.Fatalf("%s base must read active_reducer_work:\n%s", tc.name, baseSection)
			}
			if strings.Contains(baseSection, "FROM fact_work_items") {
				t.Fatalf("%s base still scans fact_work_items:\n%s", tc.name, baseSection)
			}

			// live_fence_keys must not project raw payload or filter by $2 / claim_until,
			// and both reducer_source_inflight and reducer_domain_inflight must read from it.
			fenceSection := sqlCTESlice(t, tc.query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
			if strings.Contains(fenceSection, "AS payload") || strings.Contains(fenceSection, ", payload\n") {
				t.Fatalf("%s live_fence_keys must not carry raw payload:\n%s", tc.name, fenceSection)
			}
			srcInflight := sqlCTESlice(t, tc.query, "reducer_source_inflight AS MATERIALIZED (", "reducer_domain_inflight AS MATERIALIZED (")
			domInflight := sqlCTESlice(t, tc.query, "reducer_domain_inflight AS MATERIALIZED (", "active_reducer_work AS MATERIALIZED (")
			for label, sec := range map[string]string{
				"reducer_source_inflight": srcInflight,
				"reducer_domain_inflight": domInflight,
			} {
				if !strings.Contains(sec, "FROM live_fence_keys") || !strings.Contains(sec, "WHERE claim_until > $1") {
					t.Fatalf("%s %s must aggregate live_fence_keys WHERE claim_until > $1:\n%s", tc.name, label, sec)
				}
				if strings.Contains(sec, "FROM fact_work_items") {
					t.Fatalf("%s %s still scans fact_work_items:\n%s", tc.name, label, sec)
				}
			}

			// Active-eligibility visibility filter appears once in the shared candidate
			// chain (only in active_reducer_work), plus the two EvalPlanQual
			// lock_target rechecks in batch_claim.
			if got := strings.Count(tc.query, "visible_at <= clock_timestamp()"); got != tc.wantVisible {
				t.Fatalf("%s scans active reducer visibility %d times, want %d", tc.name, got, tc.wantVisible)
			}
		})
	}
}

func sqlCTESlice(t *testing.T, query, startNeedle, endNeedle string) string {
	t.Helper()
	start := strings.Index(query, startNeedle)
	if start < 0 {
		t.Fatalf("query missing start marker %q", startNeedle)
	}
	rest := query[start:]
	end := strings.Index(rest, endNeedle)
	if end < 0 {
		t.Fatalf("query missing end marker %q after %q", endNeedle, startNeedle)
	}
	return rest[:end]
}
