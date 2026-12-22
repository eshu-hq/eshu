// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestClaimBatchGatePrecomputeCTEs is the query-shape gate for issue #10565
// step 1 as reduced by the claim CTE scan cleanup: the batch claim evaluates
// the readiness gate as two 1-to-0/1 LEFT JOINs in `base` over the single
// active_reducer_work scan, instead of materializing a separate missing set
// that re-scans the active rows or running the gate as a target-list
// SubPlan per row. The NornicDB projector-drain and semantic-cap gates
// deleted in #12918 leave no gate columns behind.
func TestClaimBatchGatePrecomputeCTEs(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	for _, want := range []string{
		"(readiness_req.domain IS NULL OR readiness_phase.ready IS TRUE) AS readiness_ok",
		"FROM active_reducer_work AS w",
		"LEFT JOIN reducer_claim_readiness_domains AS readiness_req",
		"LEFT JOIN domain_readiness_gates AS readiness_phase",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing join-gate construct %q", want)
		}
	}
	// The dead gate columns stay deleted: base projects exactly the columns
	// the representative builders read, and none of them is a constant.
	baseHead := cteBody(query, "base AS MATERIALIZED (", "FROM active_reducer_work AS w")
	if strings.Contains(baseHead, "true AS ") {
		t.Fatalf("base still projects a constant-true gate column:\n%s", baseHead)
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
// guard: base's readiness joins must be generated from the same Go sources
// as the shipped gate (the observability exemption and gate-unit fragments
// reducerClaimReadinessGateSQL itself composes), and the joins must be the
// predicate-for-predicate join form of that gate: same domain match, same
// exemption, same (scope, generation, gate class, gate unit) probe, same
// ready test. A future gate edit then flows into both forms instead of
// silently diverging. Comparison is whitespace-normalized because base
// embeds the fragments at its own indentation.
func TestClaimBatchGatePrecomputeDerivedFromShippedSources(t *testing.T) {
	t.Parallel()

	if !strings.Contains(claimReducerWorkBatchQuery, reducerClaimActiveReducerWorkCTE()) {
		t.Fatal("batch claim query does not contain reducerClaimActiveReducerWorkCTE() verbatim: " +
			"the active scan must be generated from the same Go source as the shipped query")
	}
	joins := reducerClaimBatchReadinessJoinsSQL()
	if !strings.Contains(claimReducerWorkBatchQuery, joins) {
		t.Fatal("batch claim query does not contain reducerClaimBatchReadinessJoinsSQL() verbatim")
	}
	gate := reducerClaimReadinessGateSQL("w", "readiness_req", "readiness_phase")
	for _, fragment := range []string{
		reducerClaimReadinessObservabilityExemptionSQL("w"),
		reducerClaimReadinessGateUnitSQL("w", "readiness_req"),
	} {
		if !strings.Contains(normClaimGateWS(gate), normClaimGateWS(fragment)) {
			t.Fatalf("shipped readiness gate no longer composes fragment %q", fragment)
		}
		if !strings.Contains(normClaimGateWS(joins), normClaimGateWS(fragment)) {
			t.Fatalf("base readiness joins do not carry shipped gate fragment:\n%s", fragment)
		}
	}
	for _, want := range []string{
		"readiness_req.domain = w.domain",
		"readiness_phase.generation_id = w.generation_id",
		"readiness_phase.gate_class = readiness_req.gate_class",
		"readiness_phase.ready = TRUE",
	} {
		if !strings.Contains(gate, want) || !strings.Contains(joins, want) {
			t.Fatalf("gate and joins diverge on predicate %q", want)
		}
	}
	// base guards scope_id and gate_unit_id on readiness_req.domain IS NOT NULL
	// so Hash Left Join never detoasts w.scope_id or w.payload on non-gated rows (#11941).
	if !strings.Contains(gate, "readiness_phase.scope_id = w.scope_id") {
		t.Fatal("shipped gate missing readiness_phase.scope_id = w.scope_id")
	}
	for _, want := range []string{
		"ON readiness_req.domain IS NOT NULL",
		"readiness_phase.scope_id = CASE WHEN readiness_req.domain IS NOT NULL THEN w.scope_id END",
		"readiness_phase.gate_unit_id = CASE WHEN readiness_req.domain IS NOT NULL THEN " + reducerClaimReadinessGateUnitSQL("w", "readiness_req") + " END",
	} {
		if !strings.Contains(normClaimGateWS(joins), normClaimGateWS(want)) {
			t.Fatalf("base readiness joins missing guarded predicate %q:\n%s", want, joins)
		}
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
//  2. Single narrow active_reducer_work scan ahead of the stale gate,
//     feeding stale_gate_rows and base (synthesizing narrow payload keys).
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
				"jsonb_build_object('entity_key', payload->>'entity_key', 'reason', payload->>'reason')",
			} {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("%s missing PR1 construct %q", tc.name, want)
				}
			}
			if strings.Index(tc.query, "active_reducer_work AS MATERIALIZED (") >
				strings.Index(tc.query, "stale_gate_rows AS MATERIALIZED (") {
				t.Fatalf("%s declares stale_gate_rows ahead of active_reducer_work", tc.name)
			}

			// stale_gate_rows and base must read active_reducer_work, not re-scan fact_work_items.
			staleRows := sqlCTESlice(t, tc.query, "stale_gate_rows AS MATERIALIZED (", "stale_reducer_candidates AS MATERIALIZED (")
			if !strings.Contains(staleRows, "FROM active_reducer_work AS work") {
				t.Fatalf("%s stale_gate_rows must read active_reducer_work:\n%s", tc.name, staleRows)
			}
			if strings.Contains(staleRows, "FROM fact_work_items") {
				t.Fatalf("%s stale_gate_rows still scans fact_work_items:\n%s", tc.name, staleRows)
			}
			baseSection := sqlCTESlice(t, tc.query, "base AS MATERIALIZED (", "reps_ranked AS MATERIALIZED (")
			if !strings.Contains(baseSection, "FROM active_reducer_work AS w\n") {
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
			domInflight := sqlCTESlice(t, tc.query, "reducer_domain_inflight AS MATERIALIZED (", "base AS MATERIALIZED (")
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
