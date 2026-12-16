// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestClaimBatchGatePrecomputeCTEs is the query-shape gate for issue #10565
// step 1: the batch claim must compute every admission gate once per claim as
// materialized sets/scalars (projector-live scope set, semantic scalars, the
// semantic successor rank over semantic rows only, the readiness-missing set)
// and read them through LEFT JOINs in `base`, instead of evaluating per-row
// correlated SubPlan gate expressions for every candidate row. Everything from
// `reps_ranked` onward stays byte-identical (proved set- and order-identical
// by TestClaimBatchGatePrecomputeMatchesPreChangeCandidateSetAndOrder).
func TestClaimBatchGatePrecomputeCTEs(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	for _, want := range []string{
		"projector_live_scopes AS MATERIALIZED (",
		"semantic_scalars AS MATERIALIZED (",
		"semantic_ranked AS MATERIALIZED (",
		"readiness_missing AS MATERIALIZED (",
		"(readiness_missing.work_item_id IS NULL) AS readiness_ok",
		"($5 = false OR projector_live_scopes.scope_id IS NULL) AS projector_ok",
		"CROSS JOIN semantic_scalars",
		"LEFT JOIN projector_live_scopes",
		"LEFT JOIN readiness_missing",
		"LEFT JOIN semantic_ranked",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing precomputed-gate construct %q", want)
		}
	}
	// The per-row correlated gate re-scans this rewrite exists to remove must
	// not come back: projector drain, semantic scalars/successor counts, and
	// the readiness gate evaluated once per candidate row.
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

// TestClaimBatchBaseExcludesLiveLeases pins the self-exclusion dependency the
// correctness lane named (06-review-disposition.md C-4): the precomputed
// semantic scalars drop the per-row `work_item_id <> ...` self-exclusion
// because `base` pre-filters live leases, so a base row can never count
// itself in the live semantic-inflight tally. If a future filter change lets
// live-leased rows into `base`, the precomputed scalar silently diverges by
// one — this assertion must fail loudly first.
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
				"(the precomputed semantic scalar relies on it)", want)
		}
	}
}

// TestClaimBatchScanConsolidationPR1Shape pins the three #11941 Wave 11B-PR1
// zero-DDL optimizations in both claimReducerWorkBatchQuery and
// reducerClaimBatchFunnelQuery:
//
//  1. CASE-guarded semantic_scalars (never LATERAL) + $6-capped proj_done +
//     guarded semantic_ranked.
//  2. Single global claimed/running scan in live_fence_keys feeding
//     reducer_source_inflight, reducer_domain_inflight, source_heads,
//     candidate, and semantic_scalars.sem_inflight (without carrying raw
//     payload JSONB).
//  3. Single narrow active_reducer_work scan feeding semantic_ranked,
//     readiness_missing, and base (synthesizing entity_key-only payload).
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
				"CASE\n            WHEN ($5 AND ($2::text[] IS NULL OR 'semantic_entity_materialization' = ANY($2::text[])))",
				"CASE\n            WHEN ($5 AND $6 > 0 AND ($2::text[] IS NULL OR 'semantic_entity_materialization' = ANY($2::text[])))",
				"LIMIT $6\n                ) AS proj_done_capped",
				"CASE\n            WHEN ($5 AND $7 > 0 AND ($2::text[] IS NULL OR 'semantic_entity_materialization' = ANY($2::text[])))",
			} {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("%s missing PR1 construct %q", tc.name, want)
				}
			}

			// Guarded semantic_ranked reads active_reducer_work once with $5/$7/$2 guards.
			semRanked := sqlCTESlice(t, tc.query, "semantic_ranked AS MATERIALIZED (", "readiness_missing AS MATERIALIZED (")
			for _, want := range []string{
				"FROM active_reducer_work",
				"WHERE domain = 'semantic_entity_materialization'",
				"AND $5",
				"AND $7 > 0",
				"AND ($2::text[] IS NULL OR 'semantic_entity_materialization' = ANY($2::text[]))",
			} {
				if !strings.Contains(semRanked, want) {
					t.Fatalf("%s semantic_ranked missing %q:\n%s", tc.name, want, semRanked)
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

			// semantic_scalars must use CASE (never LATERAL) and read live_fence_keys for sem_inflight.
			scalars := sqlCTESlice(t, tc.query, "semantic_scalars AS MATERIALIZED (", "active_reducer_work AS MATERIALIZED (")
			if strings.Contains(strings.ToUpper(scalars), "LATERAL") {
				t.Fatalf("%s semantic_scalars must use CASE, never LATERAL:\n%s", tc.name, scalars)
			}
			if !strings.Contains(scalars, "FROM live_fence_keys") {
				t.Fatalf("%s semantic_scalars sem_inflight must read live_fence_keys:\n%s", tc.name, scalars)
			}

			// live_fence_keys must not project raw payload or filter by $2 / claim_until,
			// and both reducer_source_inflight and reducer_domain_inflight must read from it.
			fenceSection := sqlCTESlice(t, tc.query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
			if strings.Contains(fenceSection, "AS payload") || strings.Contains(fenceSection, ", payload\n") {
				t.Fatalf("%s live_fence_keys must not carry raw payload:\n%s", tc.name, fenceSection)
			}
			srcInflight := sqlCTESlice(t, tc.query, "reducer_source_inflight AS MATERIALIZED (", "reducer_domain_inflight AS MATERIALIZED (")
			domInflight := sqlCTESlice(t, tc.query, "reducer_domain_inflight AS MATERIALIZED (", "projector_live_scopes AS MATERIALIZED (")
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
