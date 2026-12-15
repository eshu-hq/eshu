// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestClaimBatchGatePrecomputeStaleHeavyExplain is the C-2 proof for #10565
// step 1: on a stale-generation-heavy fixture (where the supersede sweep
// carries real UPDATE volume), the FULL claim — not only the candidate
// SELECT — must show the per-row SubPlan gate expressions gone.
//
//   - the OLD candidate plan still evaluates per-row SubPlans on this
//     fixture (non-vacuous: the shape the rewrite removes is present), and
//   - the NEW candidate and FULL-claim plans evaluate zero base-section
//     SubPlans, while the standalone periodic sweep (#10863) still
//     terminalizes the stale volume out of band, and
//   - the FUNNEL plan evaluates zero Update/LockRows nodes (F1: the census
//     stays a pure SELECT).
//
// Every EXPLAIN ANALYZE runs inside a transaction that rolls back, so the
// sweep UPDATE the sweep plan executes never commits and every side
// observes the identical fixture state. Timings and buffer counts are
// logged as evidence, not asserted as gates (single-sample wall time is
// not a proof, and neither fixture is production scale: see the
// production-scale caveat below).
//
// Skipped unless a DSN is provided, like the other claim proofs.
func TestClaimBatchGatePrecomputeStaleHeavyExplain(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the stale-heavy EXPLAIN proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC)
	const staleRows = 1200
	seedStaleHeavyFixture(t, ctx, db, now, staleRows)

	oldQuery := frozenPreChangeCandidate(t)
	newQuery, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT from the shipped batch claim query")
	}

	clock := now.Add(2 * time.Hour)
	candArgs := []any{clock, nil, "n/a", clock.Add(time.Hour), true, 0, 0, 8}
	fullArgs := []any{clock, nil, "explain-worker", clock.Add(time.Hour), true, 0, 0, 8}

	oldPlan := explainAnalyzeRollback(t, ctx, db, oldQuery, candArgs)
	newPlan := explainAnalyzeRollback(t, ctx, db, newQuery, candArgs)
	fullPlan := explainAnalyzeRollback(t, ctx, db, claimReducerWorkBatchQuery, fullArgs)

	oldSubPlans := countPlanToken(oldPlan, "SubPlan")
	newSubPlans := countPlanToken(newPlan, "SubPlan")
	fullSubPlans := countPlanToken(fullPlan, "SubPlan")
	t.Logf("SubPlan nodes: old-candidate=%d new-candidate=%d full-claim=%d", oldSubPlans, newSubPlans, fullSubPlans)
	t.Logf("execution time: old-candidate=%s new-candidate=%s full-claim=%s",
		planExecutionTime(oldPlan), planExecutionTime(newPlan), planExecutionTime(fullPlan))
	t.Logf("buffers: old-candidate=[%s] new-candidate=[%s] full-claim=[%s]",
		strings.Join(planBufferLines(oldPlan), " / "),
		strings.Join(planBufferLines(newPlan), " / "),
		strings.Join(planBufferLines(fullPlan), " / "))

	// SubPlan totals are scoped to the CTE base section, not the whole plan.
	// Two correct shapes keep their own subplans outside base: the sweep
	// keeps its correlated readiness gates by design (step 2 defers sweep
	// precompute), and the precompute CTEs carry once-per-claim
	// uncorrelated subplans of their own (semantic_scalars runs its counts
	// as InitPlans, readiness_missing hashes its phase lookup as one
	// hashed SubPlan evaluated once). A whole-plan count therefore rises
	// even though the per-row correlated SubPlans under base are gone.
	// What step 1 removes is exactly the per-row correlated SubPlans under
	// base, so that section must go from >=1 (old) to 0 (new, full).
	oldBaseSubPlans := countPlanToken(planCTESection(t, oldPlan, "base"), "SubPlan")
	newBaseSubPlans := countPlanToken(planCTESection(t, newPlan, "base"), "SubPlan")
	t.Logf("base-section SubPlan nodes: old-candidate=%d new-candidate=%d", oldBaseSubPlans, newBaseSubPlans)
	if oldBaseSubPlans < 1 {
		t.Fatalf("old candidate base section has no SubPlan nodes on the stale-heavy fixture; "+
			"the fixture does not exercise the removed shape:\n%s", strings.Join(oldPlan, "\n"))
	}
	if newBaseSubPlans != 0 {
		t.Fatalf("new candidate base section still evaluates %d SubPlan nodes:\n%s",
			newBaseSubPlans, strings.Join(newPlan, "\n"))
	}
	for _, want := range []string{"projector_live_scopes", "readiness_missing", "semantic_ranked", "semantic_scalars"} {
		if !strings.Contains(strings.Join(newPlan, "\n"), want) {
			t.Fatalf("new candidate plan does not execute precomputed gate %q:\n%s",
				want, strings.Join(newPlan, "\n"))
		}
	}
	if fullSubPlans != newSubPlans {
		t.Fatalf("full-claim plan SubPlans (%d) differ from new-candidate SubPlans (%d); "+
			"the lock/claim tail must add no per-row gates:\n%s",
			fullSubPlans, newSubPlans, strings.Join(fullPlan, "\n"))
	}
	if fullBaseSubPlans := countPlanToken(planCTESection(t, fullPlan, "base"), "SubPlan"); fullBaseSubPlans != 0 {
		t.Fatalf("full-claim base section still evaluates %d SubPlan nodes:\n%s",
			fullBaseSubPlans, strings.Join(fullPlan, "\n"))
	}
	claimedRows := fullClaimUpdateRows(t, fullPlan)
	t.Logf("full-claim Update node actual rows (claimed only since #10863): %d (seeded stale: %d)", claimedRows, staleRows)
	// #10863: the claim's only UPDATE is the claimed-rows update (bounded
	// by the batch limit); the stale volume is terminalized by the
	// standalone sweep, proven on its own plan against the same fixture.
	sweepPlan := explainAnalyzeRollback(t, ctx, db, supersedeStaleReducerGenerationsQuery,
		[]any{clock, nil, staleRows + 1000, ""})
	swept := fullClaimUpdateRows(t, sweepPlan)
	t.Logf("standalone sweep Update node actual rows: %d (seeded stale: %d), execution time %s",
		swept, staleRows, planExecutionTime(sweepPlan))

	// F1/F6 funnel-vs-claim pair on the same stale-heavy fixture: the
	// funnel census must show no data-modifying or locking node, and its
	// execution time is logged next to the full claim's so the evidence
	// note can record both. Neither fixture is production scale — the
	// numbers below size the funnel against the claim on identical state,
	// they do not predict production cost (net-of-funnel production scale
	// stays NOT_CHECKED until the QA-lane sustained window).
	funnelArgs := []any{clock, nil, "n/a", clock.Add(time.Hour), true, 0, 0}
	funnelPlan := explainAnalyzeRollback(t, ctx, db, reducerClaimBatchFunnelQuery, funnelArgs)
	joinedFunnel := strings.Join(funnelPlan, "\n")
	for _, banned := range []string{"Update on", "LockRows"} {
		if strings.Contains(joinedFunnel, banned) {
			t.Fatalf("funnel plan contains %q on the stale-heavy fixture; the census must stay read-only:\n%s",
				banned, joinedFunnel)
		}
	}
	t.Logf("funnel-vs-claim: funnel execution time %s, full-claim execution time %s (stale-heavy fixture, %d stale rows; not production scale)",
		planExecutionTime(funnelPlan), planExecutionTime(fullPlan), staleRows)
	t.Logf("funnel-vs-claim buffers: funnel=[%s] full-claim=[%s]",
		strings.Join(planBufferLines(funnelPlan), " / "),
		strings.Join(planBufferLines(fullPlan), " / "))
	if claimedRows > 8 {
		t.Fatalf("full-claim Update node touched %d rows, want at most the batch limit 8 claimed rows; "+
			"the claim must not terminalize stale volume inline (#10863)", claimedRows)
	}
	if swept < staleRows {
		t.Fatalf("standalone sweep Update node swept %d rows, want at least the %d seeded stale rows; "+
			"the sweep volume this proof must cover is missing", swept, staleRows)
	}
}

// seedStaleHeavyFixture seeds one scope whose active generation holds live
// claimable rows while three older generations hold staleRows pending rows in
// total. supply_chain_impact carries no readiness requirement, so the sweep
// terminalizes the stale rows (real UPDATE volume) instead of holding them
// out on readiness.
func seedStaleHeavyFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, staleRows int) {
	t.Helper()
	seedGateScope(t, ctx, db, "scope-stale-heavy", "gen-active", now.Add(3*time.Hour))
	for i := 0; i < 3; i++ {
		gen := fmt.Sprintf("gen-stale-%d", i)
		mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, 'scope-stale-heavy', 'snapshot', 'fair', $2, $2, 'superseded', $2, $2, '{}'::jsonb)`,
			gen, now.Add(time.Duration(i)*time.Hour))
	}
	insertChunk := func(gen string, start, count int) {
		t.Helper()
		var sb strings.Builder
		sb.WriteString(`INSERT INTO fact_work_items (
		    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
		    conflict_key, status, attempt_count, payload, created_at, updated_at
		) VALUES `)
		args := make([]any, 0, count*3)
		for i := 0; i < count; i++ {
			if i > 0 {
				sb.WriteString(", ")
			}
			base := len(args) + 1
			fmt.Fprintf(&sb, "($%d, 'scope-stale-heavy', '%s', 'reducer', 'supply_chain_impact', 'scope', $%d, 'pending', 0, jsonb_build_object('entity_key', $%d::text), $%d, $%d)",
				base, gen, base+1, base, base+2, base+2)
			id := fmt.Sprintf("stale-%s-%05d", gen, start+i)
			key := fmt.Sprintf("stale-key-%s-%05d", gen, start+i)
			ts := now.Add(time.Duration(start+i) * time.Second)
			args = append(args, id, key, ts)
		}
		mustExecGateArgs(t, ctx, db, sb.String(), args...)
	}
	perGen := staleRows / 3
	for i := 0; i < 3; i++ {
		insertChunk(fmt.Sprintf("gen-stale-%d", i), i*perGen, perGen)
	}
	insertChunk("gen-active", staleRows, 150)
}

// explainAnalyzeRollback runs EXPLAIN (ANALYZE, BUFFERS) for query+args
// inside a transaction that always rolls back, and returns the plan lines.
// The rollback keeps the sweep UPDATE the claim plans execute from
// committing, so repeated explains observe identical state.
func explainAnalyzeRollback(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) []string {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query, args...)
	if err != nil {
		t.Fatalf("explain analyze: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("explain returned no plan lines")
	}
	return lines
}

var planExecutionTimeRe = regexp.MustCompile(`Execution Time: ([\d.]+) ms`)

func planExecutionTime(plan []string) string {
	for _, line := range plan {
		if m := planExecutionTimeRe.FindStringSubmatch(line); m != nil {
			return m[1] + " ms"
		}
	}
	return "unknown"
}

func planBufferLines(plan []string) []string {
	var out []string
	for _, line := range plan {
		if strings.Contains(line, "Buffers:") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func countPlanToken(plan []string, token string) int {
	n := 0
	for _, line := range plan {
		n += strings.Count(line, token)
	}
	return n
}

// planCTESection returns the EXPLAIN lines of one top-level CTE section:
// from the "CTE <name>" header to (excluding) the next top-level "CTE ..."
// header. "CTE Scan on ..." probe lines inside the section do not end it.
func planCTESection(t *testing.T, plan []string, name string) []string {
	t.Helper()
	start := -1
	for i, line := range plan {
		if strings.TrimSpace(line) == "CTE "+name {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("explain plan has no CTE %q section:\n%s", name, strings.Join(plan, "\n"))
	}
	end := len(plan)
	for i := start + 1; i < len(plan); i++ {
		trimmed := strings.TrimSpace(plan[i])
		if strings.HasPrefix(trimmed, "CTE ") && !strings.HasPrefix(trimmed, "CTE Scan") {
			end = i
			break
		}
	}
	return plan[start:end]
}

var fullClaimUpdateRowsRe = regexp.MustCompile(`Update on fact_work_items.*rows=([\d.]+) loops=`)

// fullClaimUpdateRows sums actual rows across every Update on fact_work_items
// node in a plan (the claim's claimed-rows update, or the standalone
// sweep's terminalizing update). It proves the explained statement really
// executed that write volume instead of planning it away. Summing (not
// first-match) keeps the count independent of CTE plan-print order.
func fullClaimUpdateRows(t *testing.T, plan []string) int {
	t.Helper()
	total := 0
	for _, line := range plan {
		if m := fullClaimUpdateRowsRe.FindStringSubmatch(line); m != nil {
			f, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				t.Fatalf("parse Update actual rows %q: %v", m[1], err)
			}
			total += int(f)
		}
	}
	if total == 0 {
		t.Fatalf("full-claim plan has no Update on fact_work_items rows:\n%s", strings.Join(plan, "\n"))
	}
	return total
}

// derivePre11941ScanBatchQuery reconstructs the pre-PR1 (#11941 Wave 11B-PR1)
// SQL from any query built with reducerClaimBatchCandidateChainCTEs() (candidate
// SELECT, full claimReducerWorkBatchQuery, or reducerClaimBatchFunnelQuery) by
// replacing the PR1 consolidated scan/gate CTE block with the pre-PR1 SQL.
func derivePre11941ScanBatchQuery(t *testing.T, query string) string {
	t.Helper()
	const startMarker = "-- live_fence_keys: single global scan of all claimed/running reducer"
	const endMarker = "-- reps_ranked / reps: representative and fairness windows computed once over"
	if got := strings.Count(query, startMarker); got != 1 {
		t.Fatalf("expected 1 start marker %q, got %d", startMarker, got)
	}
	if got := strings.Count(query, endMarker); got != 1 {
		t.Fatalf("expected 1 end marker %q, got %d", endMarker, got)
	}
	startIdx := strings.Index(query, startMarker)
	endIdx := strings.Index(query, endMarker)
	if endIdx <= startIdx {
		t.Fatalf("invalid PR1 CTE slice order: start=%d end=%d", startIdx, endIdx)
	}
	preBlock := `reducer_source_inflight AS MATERIALIZED (
    SELECT
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown') AS reducer_source_system,
        count(*) AS reducer_source_inflight_count
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
    GROUP BY reducer_source_system
),
reducer_domain_inflight AS MATERIALIZED (
    SELECT
        domain AS reducer_domain,
        count(*) AS reducer_domain_inflight_count
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
    GROUP BY domain
),
` + reducerClaimProjectorLiveScopesCTE() + `,
semantic_scalars AS MATERIALIZED (
    SELECT
        EXISTS (
            SELECT 1 FROM fact_work_items
            WHERE stage = 'projector' AND domain = 'source_local'
              AND status IN ('pending', 'retrying', 'claimed', 'running')
        ) AS proj_any_live,
        (SELECT count(*) FROM fact_work_items
          WHERE stage = 'projector' AND domain = 'source_local'
            AND status = 'succeeded') AS proj_done,
        (SELECT count(*) FROM fact_work_items
          WHERE stage = 'reducer' AND domain = 'semantic_entity_materialization'
            AND status IN ('claimed', 'running') AND claim_until > $1) AS sem_inflight
),
semantic_ranked AS MATERIALIZED (
    SELECT work_item_id,
           row_number() OVER (ORDER BY updated_at ASC, work_item_id ASC) AS sem_rank
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND domain = 'semantic_entity_materialization'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      AND (visible_at IS NULL OR visible_at <= $1 OR (status = 'pending' AND visible_at <= clock_timestamp()))
      AND (claim_until IS NULL OR claim_until <= $1)
),
readiness_missing AS MATERIALIZED (
    SELECT w.work_item_id
    FROM fact_work_items AS w
    WHERE w.stage = 'reducer'
      AND w.status IN ('pending', 'retrying', 'claimed', 'running')
      AND ` + reducerClaimReadinessMissingPredicateSQL() + `
),
base AS MATERIALIZED (
    SELECT
        fact_work_items.work_item_id,
        fact_work_items.domain,
        fact_work_items.scope_id,
        fact_work_items.generation_id,
        fact_work_items.conflict_domain,
        COALESCE(fact_work_items.conflict_key, fact_work_items.scope_id) AS ckey,
        fact_work_items.updated_at,
        fact_work_items.status,
        COALESCE(NULLIF(BTRIM(fact_work_items.payload->>'source_system'), ''), 'unknown') AS reducer_source_system,
        CASE WHEN fact_work_items.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS is_search_doc,
        CASE WHEN fact_work_items.status IN ('claimed', 'running') THEN 0 ELSE 1 END AS claimed_running_first,
        (readiness_missing.work_item_id IS NULL) AS readiness_ok,
        ($5 = false OR projector_live_scopes.scope_id IS NULL) AS projector_ok,
        CASE WHEN fact_work_items.domain <> 'semantic_entity_materialization' THEN true
        ELSE (
            ($5 = false OR NOT semantic_scalars.proj_any_live)
            AND ($5 = false OR $6 <= 0 OR semantic_scalars.proj_done >= $6)
            AND ($5 = false OR $7 <= 0 OR semantic_scalars.sem_inflight < $7)
            AND ($5 = false OR $7 <= 0 OR COALESCE(semantic_ranked.sem_rank, 0) <= $7 - semantic_scalars.sem_inflight)
        ) END AS semantic_ok
    FROM fact_work_items
    CROSS JOIN semantic_scalars
    LEFT JOIN projector_live_scopes
      ON projector_live_scopes.scope_id = fact_work_items.scope_id
    LEFT JOIN readiness_missing
      ON readiness_missing.work_item_id = fact_work_items.work_item_id
    LEFT JOIN semantic_ranked
      ON semantic_ranked.work_item_id = fact_work_items.work_item_id
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      AND NOT EXISTS (
          SELECT 1
          FROM stale_reducer_candidates AS superseded
          WHERE superseded.work_item_id = fact_work_items.work_item_id
      )
      AND (visible_at IS NULL OR visible_at <= $1 OR (status = 'pending' AND visible_at <= clock_timestamp()))
      AND (claim_until IS NULL OR claim_until <= $1)
      AND ($2::text[] IS NULL OR domain = ANY($2::text[]))
),
live_fence_keys AS MATERIALIZED (
    SELECT conflict_domain, COALESCE(conflict_key, scope_id) AS ckey, work_item_id
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
),
`
	reconstructed := query[:startIdx] + preBlock + query[endIdx:]
	if strings.Contains(reconstructed, "active_reducer_work") {
		t.Fatal("reconstructed pre-PR1 query still mentions active_reducer_work")
	}
	return reconstructed
}

// TestClaimBatchScanConsolidationPR1Differential verifies exact 0/0 SQL
// EXCEPT ALL set and order equivalence between pre-PR1 and PR1 across all
// $5/$2/$6/$7/proj_any_live combinations, stale semantic rows, unready expired
// holders, cross-domain leases, NULL conflict keys, and search-doc priority,
// covering candidate SELECT, full ClaimBatch, and Funnel Census queries.
func TestClaimBatchScanConsolidationPR1Differential(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run PR1 differential proof")
	}

	afterCand, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT")
	}
	beforeCand := derivePre11941ScanBatchQuery(t, afterCand)
	beforeClaim := derivePre11941ScanBatchQuery(t, claimReducerWorkBatchQuery)
	beforeFunnel := derivePre11941ScanBatchQuery(t, reducerClaimBatchFunnelQuery)

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	seedPR1DifferentialFixture(t, ctx, db, now)

	clock := now.Add(2 * time.Hour)
	claimUntil := clock.Add(time.Hour)
	runMatrix := func(phase string, hasLiveProj bool) {
		t.Helper()
		filters := [][]string{
			nil,
			{"supply_chain_impact", "semantic_entity_materialization", "aws_relationship_materialization", "eshu_search_document"},
			{"supply_chain_impact", "aws_relationship_materialization"},
		}
		drains := []bool{false, true}
		projCounts := []int{0, 2, 3, 4} // 3 succeeded seeded: tests 0, <, ==, >
		semCaps := []int{0, 1, 2, 4}    // 2 live inflight seeded: tests 0, <, ==, >
		for _, filter := range filters {
			for _, drain := range drains {
				for _, projN := range projCounts {
					for _, semCap := range semCaps {
						candArgs := []any{clock, filter, "diff-worker", claimUntil, drain, projN, semCap, 100}
						funnelArgs := []any{clock, filter, "diff-worker", claimUntil, drain, projN, semCap}
						assertQueryExceptAllZero(t, ctx, db, beforeCand, afterCand, candArgs,
							fmt.Sprintf("%s/cand/drain=%v/f=%v/p=%d/s=%d", phase, drain, filter, projN, semCap))
						assertQueryExceptAllZero(t, ctx, db, beforeFunnel, reducerClaimBatchFunnelQuery, funnelArgs,
							fmt.Sprintf("%s/funnel/drain=%v/f=%v/p=%d/s=%d", phase, drain, filter, projN, semCap))
					}
				}
			}
		}
		for _, tc := range []struct {
			name   string
			filter []string
			drain  bool
			projN  int
			semCap int
		}{
			{"drain-off", nil, false, 0, 0},
			{"domain-excludes-sem", []string{"supply_chain_impact", "aws_relationship_materialization"}, true, 3, 2},
			{"sem-cap-allows", nil, true, 3, 4},
			{"sem-cap-blocks-exact", nil, true, 3, 2},
			{"proj-done-short", nil, true, 4, 4},
		} {
			claimArgs := []any{clock, tc.filter, "diff-worker", claimUntil, tc.drain, tc.projN, tc.semCap, 6}
			assertRollbackClaimDiffZero(t, ctx, db, beforeClaim, claimReducerWorkBatchQuery, claimArgs,
				fmt.Sprintf("%s/claim/%s/liveProj=%v", phase, tc.name, hasLiveProj))
		}
	}

	// Phase 1: proj_any_live = false (only succeeded source_local projectors).
	runMatrix("proj_idle", false)

	// Phase 2: proj_any_live = true (add one pending source_local projector row).
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
	    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
	    conflict_key, status, attempt_count, payload, created_at, updated_at
	) VALUES ('pr1-src-proj-live', 'scope-pr1-main', 'gen-pr1-active', 'projector', 'source_local', 'scope',
	    'scope-pr1-main', 'pending', 0, '{"entity_key":"pr1-live"}'::jsonb, $1, $1)`, now)
	runMatrix("proj_live", true)
}

func seedPR1DifferentialFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	seedGateScope(t, ctx, db, "scope-pr1-main", "gen-pr1-active", now.Add(time.Hour))
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
	    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
	    ingested_at, status, activated_at, superseded_at, payload
	) VALUES ('gen-pr1-stale', 'scope-pr1-main', 'snapshot', 'fair', $1, $1, 'superseded', $1, $1, '{}'::jsonb)`, now)
	seedGateScope(t, ctx, db, "scope-pr1-proj", "gen-pr1-proj", now.Add(time.Hour))

	ins := func(item reducerFairnessWorkItem) {
		t.Helper()
		insertReducerFairnessWorkItem(t, ctx, db, item)
	}
	// 3 succeeded source_local projector rows to test projN = 0, 2, 3, 4.
	for i := 0; i < 3; i++ {
		mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
		    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
		    conflict_key, status, attempt_count, payload, created_at, updated_at
		) VALUES ($1, 'scope-pr1-main', 'gen-pr1-active', 'projector', 'source_local', 'scope',
		    'scope-pr1-main', 'succeeded', 1, '{}'::jsonb, $2, $2)`, fmt.Sprintf("pr1-proj-done-%d", i), now)
	}
	// Stale + active semantic rows (stale must affect semantic_ranked identically).
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-sem-stale", scopeID: "scope-pr1-main", generationID: "gen-pr1-stale",
		domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-sem-stale-k",
		updatedAt: now.Add(-10 * time.Minute),
	})
	for i := 0; i < 3; i++ {
		ins(reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("pr1-sem-%d", i), scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
			domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("pr1-sem-k-%d", i),
			updatedAt: now.Add(time.Duration(i) * time.Minute),
		})
	}
	// Two live + one expired semantic leases.
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("pr1-sem-live-%d", i)
		ins(reducerFairnessWorkItem{
			workItemID: id, scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
			domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: id + "-k",
			updatedAt: now.Add(20 * time.Minute),
		})
		mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='sem-w', claim_until=$2 WHERE work_item_id=$1`, id, now.Add(3*time.Hour))
	}
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-sem-expired", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-sem-exp-k",
		updatedAt: now.Add(30 * time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='sem-exp', claim_until=$1 WHERE work_item_id='pr1-sem-expired'`, now.Add(time.Hour))

	// Unready expired holder fencing pending sibling across domains + fat JSONB payload.
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-unready-exp-holder", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "aws_relationship_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-shared-k",
		updatedAt: now.Add(time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='exp-h', claim_until=$1, payload=jsonb_build_object('entity_key','k1','big',repeat('z',4096)) WHERE work_item_id='pr1-unready-exp-holder'`, now.Add(time.Hour))
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-shared-sibling", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-shared-k",
		updatedAt: now.Add(2 * time.Minute),
	})
	// Cross-domain live holder outside subset $2 filter + NULL conflict_key -> scope_id fallback.
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-cross-domain-live", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "workload_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "scope-pr1-main",
		updatedAt: now,
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='running', lease_owner='w-cross', claim_until=$1, payload='{"entity_key":"x","source_system":""}'::jsonb WHERE work_item_id='pr1-cross-domain-live'`, now.Add(3*time.Hour))
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-null-ckey-pending", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "",
		updatedAt: now.Add(3 * time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET conflict_key=NULL WHERE work_item_id='pr1-null-ckey-pending'`)

	// Ready readiness-gated row + plain rows + search doc row.
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-aws-ready", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "aws_relationship_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-aws-ready-k",
		updatedAt: now.Add(4 * time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET payload=jsonb_build_object('entity_key','pr1-aws-ready','big',repeat('a',4096)) WHERE work_item_id='pr1-aws-ready'`)
	mustExecGateArgs(t, ctx, db, `INSERT INTO graph_projection_phase_state (
	    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
	) VALUES ('scope-pr1-main', 'pr1-aws-ready', 'gen-pr1-active', 'gen-pr1-active', 'cloud_resource_uid', 'canonical_nodes_committed', $1, $1)`, now)
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-sci-0", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-sci-k-0",
		updatedAt: now.Add(5 * time.Minute),
	})
	ins(reducerFairnessWorkItem{
		workItemID: "pr1-search-0", scopeID: "scope-pr1-main", generationID: "gen-pr1-active",
		domain: "eshu_search_document", conflictDomain: reducerConflictDomainScope, conflictKey: "pr1-search-k-0",
		updatedAt: now.Add(6 * time.Minute),
	})
}

func assertQueryExceptAllZero(t *testing.T, ctx context.Context, db *sql.DB, beforeQ, afterQ string, args []any, label string) {
	t.Helper()
	bIDs := queryOrderedRowsJSON(t, ctx, db, beforeQ, args, false)
	aIDs := queryOrderedRowsJSON(t, ctx, db, afterQ, args, false)
	if fmt.Sprint(bIDs) != fmt.Sprint(aIDs) {
		t.Fatalf("%s exact output/order mismatch:\nBEFORE=%v\nAFTER =%v", label, bIDs, aIDs)
	}
	bCore := strings.TrimRight(strings.TrimSpace(beforeQ), ";")
	aCore := strings.TrimRight(strings.TrimSpace(afterQ), ";")
	for dir, q := range map[string]string{
		"before_minus_after": "WITH b AS (" + bCore + "), a AS (" + aCore + ") SELECT * FROM b EXCEPT ALL SELECT * FROM a",
		"after_minus_before": "WITH b AS (" + bCore + "), a AS (" + aCore + ") SELECT * FROM a EXCEPT ALL SELECT * FROM b",
	} {
		if strings.Contains(strings.ToUpper(bCore), "UPDATE FACT_WORK_ITEMS AS WORK") {
			continue
		}
		if diff := queryOrderedRowsJSON(t, ctx, db, q, args, false); len(diff) != 0 {
			t.Fatalf("%s %s EXCEPT ALL returned non-zero diff rows: %v", label, dir, diff)
		}
	}
}

func assertRollbackClaimDiffZero(t *testing.T, ctx context.Context, db *sql.DB, beforeClaim, afterClaim string, args []any, label string) {
	t.Helper()
	bRows := queryOrderedRowsJSON(t, ctx, db, beforeClaim, args, true)
	aRows := queryOrderedRowsJSON(t, ctx, db, afterClaim, args, true)
	if fmt.Sprint(bRows) != fmt.Sprint(aRows) {
		t.Fatalf("%s claim output mismatch:\nBEFORE=%v\nAFTER =%v", label, bRows, aRows)
	}
}

func queryOrderedRowsJSON(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any, rollbackTx bool) []string {
	t.Helper()
	var rows *sql.Rows
	var err error
	if rollbackTx {
		tx, txErr := db.BeginTx(ctx, nil)
		if txErr != nil {
			t.Fatalf("begin tx: %v", txErr)
		}
		defer func() { _ = tx.Rollback() }()
		rows, err = tx.QueryContext(ctx, query, args...)
	} else {
		rows, err = db.QueryContext(ctx, query, args...)
	}
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		b, _ := json.Marshal(vals)
		out = append(out, string(b))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	return out
}

type pr1GenericPlanMetrics struct {
	execMS     float64
	sharedHit  int64
	sharedRead int64
	tempRead   int64
	tempWrite  int64
	textLines  []string
}

// TestClaimBatchScanConsolidationPR1TenKGenericPlanBenchmark benchmarks BEFORE
// (origin/main) vs AFTER (#11941 Wave 11B-PR1) on a 10,000+ row backlog under
// plan_cache_mode = force_generic_plan (PREPARE + EXECUTE inside rollback tx)
// and proves CASE short-circuiting ("never executed") and capped proj_done.
func TestClaimBatchScanConsolidationPR1TenKGenericPlanBenchmark(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run 10k generic-plan benchmark")
	}

	afterCand, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive candidate select")
	}
	beforeCand := derivePre11941ScanBatchQuery(t, afterCand)
	beforeClaim := derivePre11941ScanBatchQuery(t, claimReducerWorkBatchQuery)
	beforeFunnel := derivePre11941ScanBatchQuery(t, reducerClaimBatchFunnelQuery)

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	seedPR1TenKBacklog(t, ctx, db, now)
	if _, err := db.ExecContext(ctx, "VACUUM ANALYZE fact_work_items, scope_generations, ingestion_scopes, graph_projection_phase_state"); err != nil {
		t.Fatalf("vacuum analyze: %v", err)
	}

	const candParamTypes = "timestamptz, text[], text, timestamptz, boolean, integer, integer, integer"
	const funnelParamTypes = "timestamptz, text[], text, timestamptz, boolean, integer, integer"
	clockLit := "'2026-11-16T14:00:00Z'::timestamptz"
	untilLit := "'2026-11-16T15:00:00Z'::timestamptz"

	regimes := []struct {
		name      string
		paramType string
		execArgs  string
		beforeQ   string
		afterQ    string
		checkCase bool
		checkCap  bool
	}{
		{
			name:      "cand_drain_off",
			paramType: candParamTypes,
			execArgs:  clockLit + ", NULL::text[], 'bench', " + untilLit + ", false, 0, 0, 8",
			beforeQ:   beforeCand,
			afterQ:    afterCand,
			checkCase: true,
		},
		{
			name:      "cand_sem_excluded",
			paramType: candParamTypes,
			execArgs:  clockLit + ", ARRAY['supply_chain_impact','aws_relationship_materialization']::text[], 'bench', " + untilLit + ", true, 500, 4, 8",
			beforeQ:   beforeCand,
			afterQ:    afterCand,
			checkCase: true,
		},
		{
			name:      "cand_sem_enabled_cap500",
			paramType: candParamTypes,
			execArgs:  clockLit + ", NULL::text[], 'bench', " + untilLit + ", true, 500, 4, 8",
			beforeQ:   beforeCand,
			afterQ:    afterCand,
			checkCap:  true,
		},
		{
			name:      "full_claim_sem_excluded",
			paramType: candParamTypes,
			execArgs:  clockLit + ", ARRAY['supply_chain_impact','aws_relationship_materialization']::text[], 'bench', " + untilLit + ", true, 500, 4, 8",
			beforeQ:   beforeClaim,
			afterQ:    claimReducerWorkBatchQuery,
			checkCase: true,
		},
		{
			name:      "funnel_drain_off",
			paramType: funnelParamTypes,
			execArgs:  clockLit + ", NULL::text[], 'bench', " + untilLit + ", false, 0, 0",
			beforeQ:   beforeFunnel,
			afterQ:    reducerClaimBatchFunnelQuery,
			checkCase: true,
		},
	}

	for _, r := range regimes {
		r := r
		t.Run(r.name, func(t *testing.T) {
			b := runPR1GenericExplain(t, ctx, db, "pr1_b_"+r.name, r.paramType, r.beforeQ, r.execArgs)
			a := runPR1GenericExplain(t, ctx, db, "pr1_a_"+r.name, r.paramType, r.afterQ, r.execArgs)
			t.Logf("[%s] BEFORE: %.3f ms, sharedhit=%d read=%d (total_buf=%d), temp_r=%d w=%d | AFTER: %.3f ms, sharedhit=%d read=%d (total_buf=%d), temp_r=%d w=%d",
				r.name,
				b.execMS, b.sharedHit, b.sharedRead, b.sharedHit+b.sharedRead, b.tempRead, b.tempWrite,
				a.execMS, a.sharedHit, a.sharedRead, a.sharedHit+a.sharedRead, a.tempRead, a.tempWrite,
			)

			// Verify consolidated scan architecture in AFTER generic plan.
			scalarsSec := strings.Join(planCTESection(t, a.textLines, "semantic_scalars"), "\n")
			if r.checkCase {
				if !strings.Contains(scalarsSec, "(never executed)") {
					t.Fatalf("%s expected CASE short-circuit (never executed) in semantic_scalars under force_generic_plan:\n%s", r.name, scalarsSec)
				}
				semRankedSec := strings.Join(planCTESection(t, a.textLines, "semantic_ranked"), "\n")
				if strings.Contains(semRankedSec, "active_reducer_work") && !strings.Contains(semRankedSec, "never executed") {
					t.Fatalf("%s expected semantic_ranked scan short-circuited under force_generic_plan:\n%s", r.name, semRankedSec)
				}
			}
			if r.checkCap {
				if !strings.Contains(scalarsSec, "rows=500") {
					t.Fatalf("%s expected proj_done capped at rows=500 in semantic_scalars:\n%s", r.name, scalarsSec)
				}
			}
			fenceSec := strings.Join(planCTESection(t, a.textLines, "live_fence_keys"), "\n")
			if strings.Contains(fenceSec, "Seq Scan on fact_work_items") {
				t.Fatalf("%s live_fence_keys regressed to Seq Scan:\n%s", r.name, fenceSec)
			}
			for _, cteName := range []string{"readiness_missing", "base"} {
				sec := strings.Join(planCTESection(t, a.textLines, cteName), "\n")
				if strings.Contains(sec, "on fact_work_items") {
					t.Fatalf("%s %s still scans fact_work_items directly:\n%s", r.name, cteName, sec)
				}
			}
		})
	}
}

func seedPR1TenKBacklog(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	seedGateScope(t, ctx, db, "scope-pr1-10k", "gen-10k-active", now.Add(time.Hour))
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
	    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
	    ingested_at, status, activated_at, superseded_at, payload
	) VALUES ('gen-10k-stale', 'scope-pr1-10k', 'snapshot', 'fair', $1, $1, 'superseded', $1, $1, '{}'::jsonb)`, now)

	// 5,000 succeeded source_local projector rows (tests proj_done cap at $6=500).
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
	    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
	    conflict_key, status, attempt_count, payload, created_at, updated_at
	)
	SELECT 'bench-proj-' || g, 'scope-pr1-10k', 'gen-10k-active', 'projector', 'source_local', 'scope',
	       'scope-pr1-10k', 'succeeded', 1, jsonb_build_object('entity_key', 'p-' || g), $1, $1
	FROM generate_series(1, 5000) AS g`, now)

	// 4,500 active reducer rows across domains (with fat JSONB payload on readiness-gated rows).
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
	    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
	    conflict_key, status, attempt_count, payload, created_at, updated_at
	)
	SELECT
	    'bench-red-' || g,
	    'scope-pr1-10k',
	    CASE WHEN g <= 500 THEN 'gen-10k-stale' ELSE 'gen-10k-active' END,
	    'reducer',
	    CASE
	        WHEN g % 10 = 0 THEN 'semantic_entity_materialization'
	        WHEN g % 10 IN (1, 2, 3) THEN 'aws_relationship_materialization'
	        WHEN g % 10 = 9 THEN 'eshu_search_document'
	        ELSE 'supply_chain_impact'
	    END,
	    'scope',
	    'bench-key-' || g,
	    CASE WHEN g BETWEEN 501 AND 560 THEN 'claimed' ELSE 'pending' END,
	    0,
	    jsonb_build_object('entity_key', 'ek-' || g, 'source_system', CASE WHEN g % 2 = 0 THEN 'aws' ELSE 'github' END, 'blob', repeat('x', 512)),
	    $1::timestamptz,
	    $1::timestamptz + (g * interval '1 millisecond')
	FROM generate_series(1, 5000) AS g`, now)

	// 40 live leases and 20 expired leases among rows 501..560.
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items
	SET lease_owner = 'bench-holder',
	    claim_until = CASE WHEN substring(work_item_id from 11)::int <= 540 THEN $1::timestamptz ELSE $2::timestamptz END
	WHERE work_item_id LIKE 'bench-red-%' AND status = 'claimed'`, now.Add(5*time.Hour), now.Add(time.Hour))

	// Commit readiness phases for half the aws_relationship_materialization rows.
	mustExecGateArgs(t, ctx, db, `INSERT INTO graph_projection_phase_state (
	    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
	)
	SELECT 'scope-pr1-10k', 'ek-' || g, 'gen-10k-active', 'gen-10k-active', 'cloud_resource_uid', 'canonical_nodes_committed', $1, $1
	FROM generate_series(1, 5000) AS g
	WHERE g % 10 = 1`, now)
}

func runPR1GenericExplain(t *testing.T, ctx context.Context, db *sql.DB, stmtName, paramTypes, query, execArgs string) pr1GenericPlanMetrics {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("set force_generic_plan: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "RESET plan_cache_mode")
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "DEALLOCATE "+stmtName)
	}()
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" ("+paramTypes+") AS "+query); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}

	execOnce := func(prefix string) []string {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		rows, err := tx.QueryContext(ctx, prefix+"EXECUTE "+stmtName+"("+execArgs+")")
		if err != nil {
			t.Fatalf("exec %s: %v", stmtName, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if prefix == "" {
				// Warmup run: discard result columns.
				cols, _ := rows.Columns()
				dst := make([]sql.RawBytes, len(cols))
				ptrs := make([]any, len(cols))
				for i := range dst {
					ptrs[i] = &dst[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatalf("warmup scan: %v", err)
				}
				continue
			}
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("explain scan: %v", err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows err: %v", err)
		}
		return lines
	}

	execOnce("") // Warm buffer pool & verify generic plan executes cleanly.
	jsonLines := execOnce("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ")
	textLines := execOnce("EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) ")

	var parsed []struct {
		ExecutionTime float64        `json:"Execution Time"`
		Plan          map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(strings.Join(jsonLines, "\n")), &parsed); err != nil || len(parsed) == 0 {
		t.Fatalf("unmarshal explain json for %s: %v", stmtName, err)
	}
	getInt := func(k string) int64 {
		v, _ := parsed[0].Plan[k].(float64)
		return int64(v)
	}
	return pr1GenericPlanMetrics{
		execMS:     parsed[0].ExecutionTime,
		sharedHit:  getInt("Shared Hit Blocks"),
		sharedRead: getInt("Shared Read Blocks"),
		tempRead:   getInt("Temp Read Blocks"),
		tempWrite:  getInt("Temp Written Blocks"),
		textLines:  textLines,
	}
}
