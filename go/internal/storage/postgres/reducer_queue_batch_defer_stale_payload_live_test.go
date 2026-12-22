// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason ClaimBatch zero-DDL optimization differential, idle-lane zero-scope-scan, and scaled 2,500-row TOASTed EXPLAIN proof (#11941: defer supply_chain_impact fanout payload probe to stale_reducer_candidates, guard base domain_readiness_gates join on readiness_req.domain IS NOT NULL, guard stale_gate_rows ingestion_scopes scan on EXISTS pending/retrying active_reducer_work, and replace source_heads DISTINCT ON with HashAggregate min(domain_order_rn) plus C-collation conflict/domain partition keys), gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// deferStalePayloadTransforms pairs each shipped #11941 optimization fragment
// with the exact pre-change fragment it replaced so the live differential and
// scaled EXPLAIN proof derive their BEFORE statement mechanically from the
// shipped claimReducerWorkBatchQuery instead of hand-copying a frozen query
// that could drift false-green.
func deferStalePayloadTransforms() []struct {
	name   string
	after  string
	before string
	count  int
} {
	sciDomain := string(reducercontract.DomainSupplyChainImpact)
	return []struct {
		name   string
		after  string
		before string
		count  int
	}{
		{
			name:  "active_reducer_work_sci_payload",
			after: "        CASE WHEN domain = '" + sciDomain + "' THEN '{}'::jsonb",
			before: `        CASE WHEN domain = '` + sciDomain + `' THEN
            jsonb_build_object(
                '` + supplychaincore.PayloadKeyTrigger + `', payload->>'` + supplychaincore.PayloadKeyTrigger + `',
                '` + supplychaincore.PayloadKeyFanOutOwed + `', payload->>'` + supplychaincore.PayloadKeyFanOutOwed + `',
                '` + supplychaincore.PayloadKeyFanOutRemaining + `', CASE
                    WHEN status IN ('pending', 'retrying')
                     AND jsonb_typeof(payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') = 'array'
                     AND jsonb_array_length(payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') > 0
                    THEN '["owed"]'::jsonb ELSE '[]'::jsonb END)`,
			count: 1,
		},
		{
			name: "stale_gate_idle_lane_exists_guard",
			after: `              WHERE active_generation_id IS NOT NULL
                AND EXISTS (
                    SELECT 1
                    FROM active_reducer_work
                    WHERE status IN ('pending', 'retrying')
                )
              OFFSET 0`,
			before: `              WHERE active_generation_id IS NOT NULL
              OFFSET 0`,
			count: 1,
		},
		{
			name: "stale_reducer_candidates_deferred_sci_spare",
			after: `      AND (
        stale.domain <> 'supply_chain_impact'
        OR NOT (
          (
            scope.present_active_generation_id IS NOT NULL
            AND stale.generation_id <> scope.active_generation_id
            AND (
              stale_generation.ingested_at < scope.active_ingested_at
              OR (
                stale_generation.ingested_at = scope.active_ingested_at
                AND stale_generation.generation_id < scope.active_generation_id
              )
            )
          )
          OR (
            scope.active_generation_id IS NULL
            AND stale_generation.status = 'superseded'
          )
        )
        OR EXISTS (
          SELECT 1
          FROM (
            SELECT stale_fwi.domain, stale_fwi.payload
            FROM fact_work_items AS stale_fwi
            WHERE stale_fwi.work_item_id = stale.work_item_id
          ) AS stale
          WHERE ` + supplyChainFanOutDebtSpareSQL + `
        )
      )`,
			before: "      AND " + supplyChainFanOutDebtSpareSQL,
			count:  1,
		},
		{
			name: "base_readiness_join_guard",
			after: `    LEFT JOIN domain_readiness_gates AS readiness_phase
      ON readiness_req.domain IS NOT NULL
     AND readiness_phase.scope_id = CASE WHEN readiness_req.domain IS NOT NULL THEN w.scope_id END
     AND readiness_phase.generation_id = w.generation_id
     AND readiness_phase.gate_class = readiness_req.gate_class
     AND readiness_phase.gate_unit_id = CASE WHEN readiness_req.domain IS NOT NULL THEN ` + reducerClaimReadinessGateUnitSQL("w", "readiness_req") + ` END
     AND readiness_phase.ready = TRUE`,
			before: `    LEFT JOIN domain_readiness_gates AS readiness_phase
      ON readiness_phase.scope_id = w.scope_id
     AND readiness_phase.generation_id = w.generation_id
     AND readiness_phase.gate_class = readiness_req.gate_class
     AND readiness_phase.gate_unit_id = ` + reducerClaimReadinessGateUnitSQL("w", "readiness_req") + `
     AND readiness_phase.ready = TRUE`,
			count: 1,
		},
		{
			name: "base_conflict_key_collate_c",
			after: `        w.conflict_domain COLLATE "C" AS conflict_domain,
        w.ckey COLLATE "C" AS ckey,`,
			before: `        w.conflict_domain,
        w.ckey,`,
			count: 1,
		},
		{
			name: "lfk_conflict_key_collate_c",
			after: `                conflict_domain COLLATE "C" AS conflict_domain,
                ckey COLLATE "C" AS ckey,
                count(*) AS holder_count,
                min(work_item_id) AS holder_work_item_id
            FROM live_fence_keys
            GROUP BY conflict_domain COLLATE "C", ckey COLLATE "C"`,
			before: `                conflict_domain,
                ckey,
                count(*) AS holder_count,
                min(work_item_id) AS holder_work_item_id
            FROM live_fence_keys
            GROUP BY conflict_domain, ckey`,
			count: 1,
		},
		{
			name: "reps_domain_window_and_order_rn",
			after: `        (
            sum(CASE WHEN fair_same_rn = 1 AND not_live_fenced THEN 1 ELSE 0 END) OVER w_domain
            - CASE WHEN fair_same_rn = 1 AND not_live_fenced THEN 1 ELSE 0 END
        ) AS reducer_domain_fair_rank,
        row_number() OVER w_domain AS domain_order_rn
    FROM reps_ranked
    WINDOW w_domain AS (
        PARTITION BY domain COLLATE "C"
        ORDER BY updated_at ASC, work_item_id ASC
        ROWS UNBOUNDED PRECEDING
    )`,
			before: `        (
            sum(CASE WHEN fair_same_rn = 1 AND not_live_fenced THEN 1 ELSE 0 END) OVER (
                PARTITION BY domain
                ORDER BY updated_at ASC, work_item_id ASC
                ROWS UNBOUNDED PRECEDING
            )
            - CASE WHEN fair_same_rn = 1 AND not_live_fenced THEN 1 ELSE 0 END
        ) AS reducer_domain_fair_rank
    FROM reps_ranked`,
			count: 1,
		},
		{
			name: "source_heads_hash_aggregate",
			after: `source_heads AS MATERIALIZED (
    SELECT
        domain,
        reducer_source_system,
        min(domain_order_rn) AS head_order_rn
    FROM reps
    WHERE reps.same_rn = 1
      AND reps.not_live_fenced
    GROUP BY domain, reducer_source_system
),`,
			before: `source_heads AS MATERIALIZED (
    SELECT DISTINCT ON (domain, reducer_source_system) work_item_id
    FROM reps
    WHERE reps.same_rn = 1
      AND reps.not_live_fenced
    ORDER BY domain, reducer_source_system, is_search_doc ASC, updated_at ASC, work_item_id ASC
),`,
			count: 1,
		},
		{
			name:   "candidate_source_fair_rank",
			after:  "        CASE WHEN reps.domain_order_rn = source_heads.head_order_rn THEN 0 ELSE 1 END AS reducer_source_fair_rank,",
			before: "        CASE WHEN reps.work_item_id = source_heads.work_item_id THEN 0 ELSE 1 END AS reducer_source_fair_rank,",
			count:  1,
		},
		{
			name: "candidate_source_heads_join",
			after: `    LEFT JOIN source_heads
      ON source_heads.domain = reps.domain
     AND source_heads.reducer_source_system = reps.reducer_source_system`,
			before: `    LEFT JOIN source_heads
      ON source_heads.work_item_id = reps.work_item_id`,
			count: 1,
		},
	}
}

func derivePreDeferStalePayloadQuery(t *testing.T, shipped string) string {
	t.Helper()
	derived := shipped
	for _, tr := range deferStalePayloadTransforms() {
		if got := strings.Count(derived, tr.after); got != tr.count {
			t.Fatalf("transform %s: shipped query carries after fragment %d times, want %d", tr.name, got, tr.count)
		}
		derived = strings.ReplaceAll(derived, tr.after, tr.before)
		if strings.Contains(derived, tr.after) {
			t.Fatalf("transform %s: after fragment survived rewrite", tr.name)
		}
	}
	if derived == shipped {
		t.Fatal("derived pre-change query is byte-identical to shipped query")
	}
	return derived
}

// TestClaimBatchDeferStalePayloadShape pins all four zero-DDL optimizations in
// both claimReducerWorkBatchQuery and reducerClaimBatchFunnelQuery.
func TestClaimBatchDeferStalePayloadShape(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"claim":  claimReducerWorkBatchQuery,
		"funnel": reducerClaimBatchFunnelQuery,
	} {
		active := cteBody(query, "active_reducer_work AS MATERIALIZED (", "stale_gate_rows AS MATERIALIZED (")
		if strings.Contains(active, supplychaincore.PayloadKeyFanOutOwed) ||
			strings.Contains(active, supplychaincore.PayloadKeyFanOutRemaining) {
			t.Fatalf("%s active_reducer_work still probes supply_chain_impact fanout keys:\n%s", name, active)
		}
		if !strings.Contains(active, "CASE WHEN domain = 'supply_chain_impact' THEN '{}'::jsonb") {
			t.Fatalf("%s active_reducer_work missing '{}' short-circuit for supply_chain_impact:\n%s", name, active)
		}
		staleRows := cteBody(query, "stale_gate_rows AS MATERIALIZED (", "stale_reducer_candidates AS MATERIALIZED (")
		if !strings.Contains(staleRows, "AND EXISTS (\n                    SELECT 1\n                    FROM active_reducer_work\n                    WHERE status IN ('pending', 'retrying')") {
			t.Fatalf("%s stale_gate_rows missing idle-lane EXISTS guard:\n%s", name, staleRows)
		}
		base := cteBody(query, "base AS MATERIALIZED (", "reps_ranked AS MATERIALIZED (")
		if !strings.Contains(base, "ON readiness_req.domain IS NOT NULL") ||
			!strings.Contains(base, "readiness_phase.scope_id = CASE WHEN readiness_req.domain IS NOT NULL THEN w.scope_id END") {
			t.Fatalf("%s base missing guarded domain_readiness_gates join:\n%s", name, base)
		}
		reps := cteBody(query, "reps AS MATERIALIZED (", "source_heads AS MATERIALIZED (")
		if !strings.Contains(reps, `PARTITION BY domain COLLATE "C"`) ||
			!strings.Contains(reps, "row_number() OVER w_domain AS domain_order_rn") {
			t.Fatalf("%s reps missing C-collation domain window / domain_order_rn:\n%s", name, reps)
		}
		sourceHeads := cteBody(query, "source_heads AS MATERIALIZED (", "candidate AS (")
		if !strings.Contains(sourceHeads, "min(domain_order_rn) AS head_order_rn") ||
			!strings.Contains(sourceHeads, "GROUP BY domain, reducer_source_system") ||
			strings.Contains(sourceHeads, "DISTINCT ON") {
			t.Fatalf("%s source_heads must use HashAggregate min(domain_order_rn):\n%s", name, sourceHeads)
		}
	}
}

// TestClaimBatchDeferStalePayloadDeriveGuard verifies the mechanical BEFORE
// derivation on both the batch claim and the funnel census without a database.
func TestClaimBatchDeferStalePayloadDeriveGuard(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"claim":  claimReducerWorkBatchQuery,
		"funnel": reducerClaimBatchFunnelQuery,
	} {
		derived := derivePreDeferStalePayloadQuery(t, query)
		if !strings.Contains(derived, "SELECT DISTINCT ON (domain, reducer_source_system) work_item_id") {
			t.Fatalf("%s derived pre-change query missing DISTINCT ON source_heads", name)
		}
		if !strings.Contains(derived, supplychaincore.PayloadKeyFanOutRemaining) {
			t.Fatalf("%s derived pre-change query missing active_reducer_work fanout probe", name)
		}
	}
}

// seedDeferStalePayloadParityFixture seeds a comprehensive multi-domain,
// multi-source parity fixture including verified out-of-line TOASTed >2.5 KB
// supply_chain_impact fanout_remaining payloads, readiness-gated domains
// (ready, unready, observability-only exemptions), stale-generation rows
// (spared by TOASTed fanout debt and non-spared), expired-lease holds
// (including a fair_rank=0 tie between an expired hold and a newer pending
// sibling in the same (domain, source_system)), live-fenced keys, and
// eshu_search_document rows.
func seedDeferStalePayloadParityFixture(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	t0 := time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC)
	seedGateScope(t, ctx, db, "scope-dsp", "gen-dsp-active", t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ('gen-dsp-old', 'scope-dsp', 'snapshot', 'fair', $1, $1, 'superseded', $1, $2, '{}'::jsonb)`,
		t0.Add(-2*time.Hour), t0)

	// Build an incompressible >2.5 KB JSONB array for fanout_remaining so
	// PostgreSQL stores payload out of line in pg_toast.
	var toastedHolders []string
	for i := range 90 {
		toastedHolders = append(toastedHolders, fmt.Sprintf(`"holder-%02d-%08x-%08x-%08x"`, i, i*2654435761, (i+17)*1597334677, (i+99)*2246822519))
	}
	toastedRemaining := "[" + strings.Join(toastedHolders, ",") + "]"
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

	ins := func(id, gen, domain, key, status, payload string, min int, claimUntil any) {
		scanCleanupInsert(t, ctx, db, id, "scope-dsp", gen, domain, key, status, payload, at(min), claimUntil)
	}
	plain := func(id, src string) string {
		return fmt.Sprintf(`{"entity_key":%q,"reason":"dsp-parity","source_system":%q}`, id, src)
	}

	// 1. Active supply_chain_impact rows across multiple sources with TOASTed payload (>2.5 KB).
	ins("dsp-sci-active-aws-1", "gen-dsp-active", "supply_chain_impact", "k-sci-a1", "pending",
		fmt.Sprintf(`{"source_system":"aws","fanout_owed":true,"fanout_remaining":%s}`, toastedRemaining), 10, nil)
	ins("dsp-sci-active-gcp-1", "gen-dsp-active", "supply_chain_impact", "k-sci-g1", "pending",
		fmt.Sprintf(`{"source_system":"gcp","fanout_owed":false,"fanout_remaining":%s}`, toastedRemaining), 11, nil)

	// 2. Stale supply_chain_impact rows: spared by TOASTed fanout_remaining,
	//    spared by fanout_owed, NOT spared (empty array), NOT spared (manifest_dependency trigger).
	ins("dsp-sci-stale-spared-rem", "gen-dsp-old", "supply_chain_impact", "k-sci-sr", "pending",
		fmt.Sprintf(`{"source_system":"aws","fanout_remaining":%s}`, toastedRemaining), 12, nil)
	ins("dsp-sci-stale-spared-owed", "gen-dsp-old", "supply_chain_impact", "k-sci-so", "pending",
		fmt.Sprintf(`{"source_system":"git","fanout_owed":"true","pad":%s}`, toastedRemaining), 13, nil)
	ins("dsp-sci-stale-fenced-empty", "gen-dsp-old", "supply_chain_impact", "k-sci-fe", "pending",
		fmt.Sprintf(`{"source_system":"aws","fanout_remaining":[],"pad":%s}`, toastedRemaining), 14, nil)
	ins("dsp-sci-stale-fenced-marker", "gen-dsp-old", "supply_chain_impact", "k-sci-fm", "pending",
		fmt.Sprintf(`{"source_system":"aws","trigger":"manifest_dependency","fanout_owed":"true","fanout_remaining":%s}`, toastedRemaining), 15, nil)

	// 3. Non-impact stale row (fenced).
	ins("dsp-dm-stale-fenced", "gen-dsp-old", "deployment_mapping", "k-dm-stale", "pending", plain("dsp-dm-stale-fenced", "git"), 16, nil)

	// 4. Readiness-gated domains: ready, unready, and observability-only exemptions.
	ins("dsp-aws-ready", "gen-dsp-active", "aws_relationship_materialization", "k-aws-ready", "pending", plain("dsp-aws-ready", "aws"), 17, nil)
	scanCleanupPhase(t, ctx, db, "scope-dsp", "dsp-aws-ready", "gen-dsp-active", "cloud_resource_uid", t0)
	ins("dsp-aws-unready", "gen-dsp-active", "aws_relationship_materialization", "k-aws-unready", "pending", plain("dsp-aws-unready", "aws"), 18, nil)
	ins("dsp-obs-topo", "gen-dsp-active", "observability_coverage_materialization", "k-obs-topo", "pending",
		`{"entity_key":"observability_topology:scope-dsp","reason":"topology","source_system":"aws"}`, 19, nil)
	ins("dsp-obs-legacy", "gen-dsp-active", "observability_coverage_materialization", "k-obs-legacy", "pending",
		`{"entity_key":"dsp-obs-legacy","reason":"observability source facts observed","source_system":"gcp"}`, 20, nil)
	ins("dsp-obs-unready", "gen-dsp-active", "observability_coverage_materialization", "k-obs-unready", "pending", plain("dsp-obs-unready", "aws"), 21, nil)

	// 5. Expired-lease hold fair_rank tie regression case:
	//    On (deployment_mapping, git), k-tie-1 has an older pending sibling (t+1m)
	//    and an expired claimed hold (t+5m, fair_same_rn=2 => peer_flag=0 =>
	//    reducer_domain_fair_rank=0). On k-tie-2, a newer pending row (t+6m,
	//    fair_same_rn=1 => peer_flag=1) ALSO gets reducer_domain_fair_rank=0!
	//    source_heads via min(domain_order_rn) must select ONLY the expired hold
	//    as reducer_source_fair_rank=0, matching DISTINCT ON exactly.
	ins("dsp-tie-pending-old", "gen-dsp-active", "deployment_mapping", "k-tie-1", "pending", plain("dsp-tie-pending-old", "git"), 1, nil)
	ins("dsp-tie-expired-hold", "gen-dsp-active", "deployment_mapping", "k-tie-1", "claimed", plain("dsp-tie-expired-hold", "git"), 5, t0.Add(time.Hour))
	ins("dsp-tie-pending-new", "gen-dsp-active", "deployment_mapping", "k-tie-2", "pending", plain("dsp-tie-pending-new", "git"), 6, nil)

	// 6. Live-leased holder fencing its sibling + multi-source peers.
	ins("dsp-live-sibling", "gen-dsp-active", "workload_materialization", "k-live-wm", "pending", plain("dsp-live-sibling", "git"), 2, nil)
	ins("dsp-live-holder", "gen-dsp-active", "workload_materialization", "k-live-wm", "claimed", plain("dsp-live-holder", "git"), 3, t0.Add(5*time.Hour))
	ins("dsp-wm-free-aws", "gen-dsp-active", "workload_materialization", "k-free-wm-aws", "pending", plain("dsp-wm-free-aws", "aws"), 22, nil)
	ins("dsp-wm-free-gcp", "gen-dsp-active", "workload_materialization", "k-free-wm-gcp", "pending", plain("dsp-wm-free-gcp", "gcp"), 23, nil)

	// 7. Search documents (priority-1 reserved slot).
	ins("dsp-search-1", "gen-dsp-active", "eshu_search_document", "k-search-1", "pending", plain("dsp-search-1", "git"), 24, nil)
	ins("dsp-search-2", "gen-dsp-active", "eshu_search_document", "k-search-2", "pending", plain("dsp-search-2", "aws"), 25, nil)

	// Verify the supply_chain_impact payloads really landed out-of-line in pg_toast.
	var toastedPayloads int64
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM fact_work_items
WHERE work_item_id LIKE 'dsp-sci-%'
  AND pg_column_toast_chunk_id(payload) IS NOT NULL`).Scan(&toastedPayloads); err != nil {
		t.Fatalf("verify TOASTed supply_chain_impact payloads: %v", err)
	}
	if toastedPayloads < 4 {
		t.Fatalf("toasted supply_chain_impact payloads = %d, want >= 4 (payload must exercise pg_toast)", toastedPayloads)
	}
	return t0.Add(2 * time.Hour)
}

// TestClaimBatchDeferStalePayloadMatchesPreChangeLive proves 0/0 bidirectional
// SQL EXCEPT ALL parity on candidate rows (every projected column) and exact
// ordered ClaimBatch hand-out parity across both plan cache modes, limits,
// domain filters, and an idle lane, plus funnel census reconciliation.
func TestClaimBatchDeferStalePayloadMatchesPreChangeLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11941 ClaimBatch differential proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedDeferStalePayloadParityFixture(t, ctx, db)

	oldClaim := derivePreDeferStalePayloadQuery(t, claimReducerWorkBatchQuery)
	newCandRaw, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT from shipped claim")
	}
	oldCandRaw, ok := deriveReadOnlyCandidateSelect(oldClaim)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT from derived pre-change claim")
	}
	newCand := fullCandidateProjection(t, newCandRaw)
	oldCand := fullCandidateProjection(t, oldCandRaw)

	// True SQL bidirectional EXCEPT ALL over the full candidate projection
	// (every column including reducer_source_fair_rank and reducer_domain_fair_rank).
	exceptAllCount := func(mode string, qA, qB string, args []any) int64 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin except tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
			t.Fatalf("set plan_cache_mode: %v", err)
		}
		var n int64
		sqlText := fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) AS diff", qA, qB)
		if err := tx.QueryRowContext(ctx, sqlText, args...).Scan(&n); err != nil {
			t.Fatalf("EXCEPT ALL query failed: %v", err)
		}
		return n
	}

	candCells := []struct {
		name   string
		filter []string
	}{
		{"all-domains", nil},
		{"sci-and-gated", []string{"supply_chain_impact", "aws_relationship_materialization", "observability_coverage_materialization"}},
		{"tie-domain", []string{"deployment_mapping"}},
		{"idle-lane", []string{"nonexistent_idle_lane"}},
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, cell := range candCells {
			args := []any{now, cell.filter, "dsp-diff", now.Add(time.Minute), 1000}
			newMinusOld := exceptAllCount(mode, newCand, oldCand, args)
			oldMinusNew := exceptAllCount(mode, oldCand, newCand, args)
			if newMinusOld != 0 || oldMinusNew != 0 {
				t.Fatalf("%s/%s: bidirectional SQL EXCEPT ALL = %d/%d, want 0/0", mode, cell.name, newMinusOld, oldMinusNew)
			}
			// Also verify the fair_rank=0 tie case gives source_fair_rank=0 ONLY to the expired hold.
			if mode == "force_custom_plan" && cell.name == "tie-domain" {
				rows := queryCandidateRows(t, ctx, db, newCand, args)
				byID := map[string]candidateRow{}
				for _, r := range rows {
					byID[r.id] = r
				}
				hold, okHold := byID["dsp-tie-expired-hold"]
				newer, okNewer := byID["dsp-tie-pending-new"]
				if !okHold || !okNewer {
					t.Fatalf("tie-domain missing expected rows: got %v", rows)
				}
				if hold.domFair != 0 || newer.domFair != 0 {
					t.Fatalf("tie-domain did not exercise domFair=0 tie: hold=%+v newer=%+v", hold, newer)
				}
				if hold.srcFair != 0 || newer.srcFair != 1 {
					t.Fatalf("tie-domain source_fair_rank mismatch: hold=%d newer=%d, want 0/1", hold.srcFair, newer.srcFair)
				}
			}
			t.Logf("%s/%s: SQL EXCEPT ALL = 0/0", mode, cell.name)
		}
	}

	// Full ordered ClaimBatch hand-out parity across limits and modes.
	claimCells := []struct {
		name   string
		limit  int
		filter []string
	}{
		{"unbounded", 1000, nil},
		{"limit-1", 1, nil},
		{"limit-2-reserved", 2, nil},
		{"limit-16", 16, nil},
		{"sci-and-gated", 1000, []string{"supply_chain_impact", "aws_relationship_materialization", "observability_coverage_materialization"}},
		{"idle-lane", 16, []string{"nonexistent_idle_lane"}},
	}
	var full []string
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, cell := range claimCells {
			args := []any{now, cell.filter, "dsp-claim", now.Add(time.Minute), cell.limit}
			newIDs := singleDetoastClaimIDs(ctx, t, db, claimReducerWorkBatchQuery, mode, args)
			oldIDs := singleDetoastClaimIDs(ctx, t, db, oldClaim, mode, args)
			if !slices.Equal(newIDs, oldIDs) {
				t.Fatalf("%s/%s: ClaimBatch order diverges:\nNEW=%v\nOLD=%v", mode, cell.name, newIDs, oldIDs)
			}
			if mode == "force_custom_plan" && cell.name == "unbounded" {
				full = newIDs
			}
		}
	}
	admitted := map[string]bool{}
	for _, id := range full {
		admitted[id] = true
	}
	for _, want := range []string{
		"dsp-sci-active-aws-1", "dsp-sci-active-gcp-1",
		"dsp-sci-stale-spared-rem", "dsp-sci-stale-spared-owed",
		"dsp-aws-ready", "dsp-obs-topo", "dsp-obs-legacy",
		"dsp-tie-expired-hold", "dsp-tie-pending-new",
		"dsp-wm-free-aws", "dsp-wm-free-gcp", "dsp-search-1", "dsp-search-2",
	} {
		if !admitted[want] {
			t.Errorf("expected row %s admitted, got %v", want, full)
		}
	}
	for _, refused := range []string{
		"dsp-sci-stale-fenced-empty", "dsp-sci-stale-fenced-marker", "dsp-dm-stale-fenced",
		"dsp-aws-unready", "dsp-obs-unready", "dsp-tie-pending-old",
		"dsp-live-sibling", "dsp-live-holder",
	} {
		if admitted[refused] {
			t.Errorf("expected row %s refused, got %v", refused, full)
		}
	}

	// Funnel reconciliation on the same fixture.
	var counts [5]int64
	if err := db.QueryRowContext(ctx, reducerClaimBatchFunnelQuery, now, nil, "dsp-claim", now.Add(time.Minute)).
		Scan(&counts[0], &counts[1], &counts[2], &counts[3], &counts[4]); err != nil {
		t.Fatalf("run funnel census: %v", err)
	}
	if counts[4] != int64(len(full)) {
		t.Fatalf("funnel representatives = %d, want claimed %d", counts[4], len(full))
	}
	if counts[0] != counts[4]+counts[1]+counts[2]+max(counts[3]-counts[4], 0) {
		t.Fatalf("funnel counts do not reconcile: %v", counts)
	}
}

type deferStalePayloadPlanStats struct {
	rootHit                int64
	factHit                int64
	scopeHit               int64
	scopeLoops             int64
	scopeOneTimeFilterGate bool
	sortNodes              int
	windowNodes            int
	tempRead               int64
	tempWritten            int64
	planningMS             float64
	executionMS            float64
}

type deferStalePayloadPlanNode struct {
	NodeType          string                      `json:"Node Type"`
	RelationName      string                      `json:"Relation Name"`
	OneTimeFilter     string                      `json:"One-Time Filter"`
	ActualLoops       int64                       `json:"Actual Loops"`
	SharedHitBlocks   int64                       `json:"Shared Hit Blocks"`
	SharedReadBlocks  int64                       `json:"Shared Read Blocks"`
	TempReadBlocks    int64                       `json:"Temp Read Blocks"`
	TempWrittenBlocks int64                       `json:"Temp Written Blocks"`
	Plans             []deferStalePayloadPlanNode `json:"Plans"`
}

type deferStalePayloadExplainDoc struct {
	Plan          deferStalePayloadPlanNode `json:"Plan"`
	PlanningTime  float64                   `json:"Planning Time"`
	ExecutionTime float64                   `json:"Execution Time"`
}

func (n *deferStalePayloadPlanNode) hasChildRelation(rel string) bool {
	if n.RelationName == rel {
		return true
	}
	for i := range n.Plans {
		if n.Plans[i].hasChildRelation(rel) {
			return true
		}
	}
	return false
}

func (n *deferStalePayloadPlanNode) walkDeferStalePayload(stats *deferStalePayloadPlanStats) {
	if n.NodeType == "Result" && n.OneTimeFilter != "" && n.hasChildRelation("ingestion_scopes") {
		stats.scopeOneTimeFilterGate = true
	}
	if n.ActualLoops > 0 {
		if strings.Contains(n.NodeType, "Sort") {
			stats.sortNodes++
		}
		if n.NodeType == "WindowAgg" {
			stats.windowNodes++
		}
		if n.RelationName == "fact_work_items" && strings.Contains(n.NodeType, "Scan") {
			stats.factHit += n.SharedHitBlocks + n.SharedReadBlocks
		}
		if n.RelationName == "ingestion_scopes" {
			stats.scopeLoops += n.ActualLoops
			stats.scopeHit += n.SharedHitBlocks + n.SharedReadBlocks
		}
	}
	for i := range n.Plans {
		n.Plans[i].walkDeferStalePayload(stats)
	}
}

func explainDeferStalePayload(ctx context.Context, t *testing.T, db *sql.DB, query, planCacheMode string, args []any) deferStalePayloadPlanStats {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var docs []deferStalePayloadExplainDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain json: err=%v docs=%d", err, len(docs))
	}
	stats := deferStalePayloadPlanStats{
		rootHit:     docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlocks,
		tempRead:    docs[0].Plan.TempReadBlocks,
		tempWritten: docs[0].Plan.TempWrittenBlocks,
		planningMS:  docs[0].PlanningTime,
		executionMS: docs[0].ExecutionTime,
	}
	docs[0].Plan.walkDeferStalePayload(&stats)
	return stats
}

// seedDeferStalePayloadScaledFixture plants 10,000 ingestion_scopes rows and a
// 2,500-active-row supply_chain_impact backlog (+ 500 succeeded rows) whose
// work_item_id, scope_id, and payload (>2.5 KB incompressible fanout_remaining)
// are all verified out-of-line in pg_toast.
func seedDeferStalePayloadScaledFixture(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	t0 := time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC)

	// 50 active scopes with >2.5 KB scope_ids (structured prefix + ~1.1 KB
	// incompressible md5 suffix so pg_toast stores them out of line while
	// compressed (scope_id + work_item_id) stays under Postgres's 2,704-byte
	// btree limit on fact_work_items_cross_scope_source_v5_idx), plus 9,950
	// additional active scopes (10,000 total) to mirror a large
	// ingestion_scopes table.
	mustExecGateArgs(t, ctx, db, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT s.sid, 'cloud', 'aws', s.sid, NULL, 'aws', s.sid, $1, $1, 'active', 'gen-dsp-s-' || i, '{}'::jsonb
FROM generate_series(1, 50) AS i
CROSS JOIN LATERAL (
    SELECT 'scope-dsp-s-' || i || '-' || repeat('segment-prefix-path/', 75) ||
           (SELECT string_agg(md5((2000 + i)::text || ':' || j::text), '')
            FROM generate_series(1, 35) AS j) AS sid
) AS s`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'scope-dsp-bg-' || i, 'repository', 'git', 'scope-dsp-bg-' || i, NULL, 'git', 'scope-dsp-bg-' || i,
       $1, $1, 'active', 'gen-dsp-bg-' || i, '{}'::jsonb
FROM generate_series(1, 9950) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
SELECT active_generation_id, scope_id, 'snapshot', 'fair', $1, $1, 'active', $1, NULL, '{}'::jsonb
FROM ingestion_scopes WHERE scope_id LIKE 'scope-dsp-%'`, t0)

	// 2,500 active supply_chain_impact rows + 500 succeeded rows across 3 sources,
	// all with >2.5 KB TOASTed work_item_id, scope_id, and JSONB payload.
	mustExecGateArgs(t, ctx, db, `WITH pad_arr AS (
    SELECT jsonb_agg('h-' || k || '-' || md5(k::text) || md5((k + 500)::text)) AS holders
    FROM generate_series(1, 45) AS k
)
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, failure_message, payload, created_at, updated_at)
SELECT w.wid, sc.scope_id, sc.active_generation_id, 'reducer',
       'supply_chain_impact', 'scope', NULL,
       CASE WHEN i <= 2500 THEN 'pending' ELSE 'succeeded' END, 0,
       (SELECT string_agg(md5((13000 + i)::text || ':' || k::text), '') FROM generate_series(1, 30) AS k),
       jsonb_build_object(
           'source_system', CASE (i % 3) WHEN 0 THEN 'aws' WHEN 1 THEN 'gcp' ELSE 'git' END,
           'trigger', 'advisory_update',
           'fanout_owed', false,
           'fanout_remaining', pad_arr.holders,
           'row_salt', md5(i::text)
       ),
       $1::timestamptz + make_interval(secs => i),
       $1::timestamptz + make_interval(secs => i)
FROM generate_series(1, 3000) AS i
CROSS JOIN pad_arr
JOIN ingestion_scopes AS sc ON sc.active_generation_id = 'gen-dsp-s-' || (1 + ((i - 1) % 50))
CROSS JOIN LATERAL (
    SELECT 'wi-dsp-s-' || i || '-' || repeat('impact-item-prefix/', 75) ||
           (SELECT string_agg(md5((9000 + i)::text || ':' || j::text), '')
            FROM generate_series(1, 35) AS j) AS wid
) AS w`, t0)
	// Also seed 1 expired claimed row on a separate idle-test domain to prove
	// idle-lane zero-scope-scan holds even when a lane has expired holds and
	// zero pending/retrying rows.
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at, claim_until, lease_owner)
SELECT 'wi-dsp-expired-only', sc.scope_id, sc.active_generation_id, 'reducer',
       'expired_only_lane_domain', 'scope', 'k-expired-only', 'claimed', 1,
       '{"source_system":"git"}'::jsonb, $1::timestamptz, $1::timestamptz, $1::timestamptz + interval '1 hour', 'dead-owner'
FROM ingestion_scopes AS sc WHERE sc.active_generation_id = 'gen-dsp-s-1'`, t0)

	mustExecGateArgs(t, ctx, db, `VACUUM ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `VACUUM ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	var scopes, active, widToast, scopeToast, payloadToast, minWidLen, minScopeLen, minPayloadLen int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ingestion_scopes`).Scan(&scopes); err != nil {
		t.Fatalf("count ingestion_scopes: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(work_item_id) IS NOT NULL),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(scope_id) IS NOT NULL),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(payload) IS NOT NULL),
    min(length(work_item_id)), min(length(scope_id)), min(octet_length(payload::text))
FROM fact_work_items WHERE domain = 'supply_chain_impact' AND status = 'pending'`).Scan(
		&active, &widToast, &scopeToast, &payloadToast, &minWidLen, &minScopeLen, &minPayloadLen); err != nil {
		t.Fatalf("verify scaled TOAST fixture: %v", err)
	}
	if scopes < 10000 || active != 2500 || widToast != 2500 || scopeToast != 2500 || payloadToast != 2500 ||
		minWidLen <= 2500 || minScopeLen <= 2500 || minPayloadLen <= 2500 {
		t.Fatalf("scaled fixture shape mismatch: scopes=%d active=%d widToast=%d scopeToast=%d payloadToast=%d minLens=%d/%d/%d",
			scopes, active, widToast, scopeToast, payloadToast, minWidLen, minScopeLen, minPayloadLen)
	}
	t.Logf("scaled fixture: ingestion_scopes=%d active_sci=%d wid_toasted=%d scope_toasted=%d payload_toasted=%d min_lens=%d/%d/%d",
		scopes, active, widToast, scopeToast, payloadToast, minWidLen, minScopeLen, minPayloadLen)
	return t0.Add(2 * time.Hour)
}

// TestClaimBatchDeferStalePayloadIdleLaneZeroScopeScanLive proves that an idle
// lane (zero pending/retrying rows in active_reducer_work, including both an
// empty domain lane and a lane with only an expired claimed hold) scans ZERO
// ingestion_scopes buffers in stale_gate_rows under both plan cache modes,
// while the derived pre-change query scanned ingestion_scopes unconditionally.
func TestClaimBatchDeferStalePayloadIdleLaneZeroScopeScanLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11941 idle-lane proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedDeferStalePayloadScaledFixture(t, ctx, db)
	oldClaim := derivePreDeferStalePayloadQuery(t, claimReducerWorkBatchQuery)

	for _, lane := range []struct {
		name   string
		filter []string
	}{
		{"empty-lane", []string{"nonexistent_idle_lane"}},
		{"expired-hold-only-lane", []string{"expired_only_lane_domain"}},
	} {
		args := []any{now, lane.filter, "dsp-idle", now.Add(time.Minute), 16}
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			before := explainDeferStalePayload(ctx, t, db, oldClaim, mode, args)
			after := explainDeferStalePayload(ctx, t, db, claimReducerWorkBatchQuery, mode, args)
			t.Logf("%s/%s BEFORE root_hit=%d scope_hit=%d scope_loops=%d one_time_gate=%v exec_ms=%.3f",
				lane.name, mode, before.rootHit, before.scopeHit, before.scopeLoops, before.scopeOneTimeFilterGate, before.executionMS)
			t.Logf("%s/%s AFTER  root_hit=%d scope_hit=%d scope_loops=%d one_time_gate=%v exec_ms=%.3f",
				lane.name, mode, after.rootHit, after.scopeHit, after.scopeLoops, after.scopeOneTimeFilterGate, after.executionMS)
			if after.scopeHit != 0 || after.scopeLoops != 0 {
				t.Errorf("%s/%s: idle lane touched ingestion_scopes (scope_hit=%d, scope_loops=%d), want 0/0",
					lane.name, mode, after.scopeHit, after.scopeLoops)
			}
			if before.scopeOneTimeFilterGate {
				t.Errorf("%s/%s: BEFORE unexpectedly had Result One-Time Filter gate over ingestion_scopes", lane.name, mode)
			}
			if !after.scopeOneTimeFilterGate {
				t.Errorf("%s/%s: AFTER missing Result One-Time Filter InitPlan gate over ingestion_scopes", lane.name, mode)
			}
		}
	}

	// Drained/deferred queue with stale planner stats (pg_statistic still
	// estimates 2,500 pending rows while actual eligible pending/retrying rows
	// = 0 and expired_only_lane_domain keeps 1 expired hold): AFTER still
	// short-circuits ingestion_scopes via its One-Time Filter with 0 buffers.
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET visible_at = GREATEST($1::timestamptz, clock_timestamp()) + interval '1 hour' WHERE status = 'pending'`, now)
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		args := []any{now, nil, "dsp-idle-deferred", now.Add(time.Minute), 16}
		after := explainDeferStalePayload(ctx, t, db, claimReducerWorkBatchQuery, mode, args)
		t.Logf("deferred-queue/%s AFTER root_hit=%d scope_hit=%d scope_loops=%d one_time_gate=%v exec_ms=%.3f",
			mode, after.rootHit, after.scopeHit, after.scopeLoops, after.scopeOneTimeFilterGate, after.executionMS)
		if after.scopeHit != 0 || after.scopeLoops != 0 {
			t.Errorf("deferred-queue/%s: AFTER touched ingestion_scopes (scope_hit=%d, scope_loops=%d), want 0/0",
				mode, after.scopeHit, after.scopeLoops)
		}
		if !after.scopeOneTimeFilterGate {
			t.Errorf("deferred-queue/%s: AFTER missing Result One-Time Filter InitPlan gate over ingestion_scopes", mode)
		}
	}
}

// TestClaimBatchDeferStalePayloadExplainScaledLive measures BEFORE vs AFTER
// EXPLAIN (ANALYZE, BUFFERS) on the scaled 2,500-active-row TOASTed
// supply_chain_impact backlog + 10,000 ingestion_scopes fixture under both
// force_custom_plan and force_generic_plan.
func TestClaimBatchDeferStalePayloadExplainScaledLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11941 scaled EXPLAIN proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedDeferStalePayloadScaledFixture(t, ctx, db)
	oldClaim := derivePreDeferStalePayloadQuery(t, claimReducerWorkBatchQuery)
	args := []any{now, []string{"supply_chain_impact"}, "dsp-scaled", now.Add(time.Minute), 16}

	median := func(query, mode string) (deferStalePayloadPlanStats, float64) {
		mustExecGateArgs(t, ctx, db, `VACUUM FULL ANALYZE fact_work_items`)
		explainDeferStalePayload(ctx, t, db, query, mode, args)
		var last deferStalePayloadPlanStats
		execs := make([]float64, 0, 5)
		for range 5 {
			last = explainDeferStalePayload(ctx, t, db, query, mode, args)
			execs = append(execs, last.executionMS)
		}
		slices.Sort(execs)
		return last, execs[len(execs)/2]
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		before, beforeMs := median(oldClaim, mode)
		after, afterMs := median(claimReducerWorkBatchQuery, mode)
		t.Logf("scaled %s BEFORE root_shared_hit=%d fact_shared_hit=%d scope_hit=%d sort_nodes=%d window_nodes=%d temp_read=%d temp_written=%d planning_ms=%.3f execution_ms=%.3f",
			mode, before.rootHit, before.factHit, before.scopeHit, before.sortNodes, before.windowNodes, before.tempRead, before.tempWritten, before.planningMS, beforeMs)
		t.Logf("scaled %s AFTER  root_shared_hit=%d fact_shared_hit=%d scope_hit=%d sort_nodes=%d window_nodes=%d temp_read=%d temp_written=%d planning_ms=%.3f execution_ms=%.3f",
			mode, after.rootHit, after.factHit, after.scopeHit, after.sortNodes, after.windowNodes, after.tempRead, after.tempWritten, after.planningMS, afterMs)
		if after.rootHit*5 > before.rootHit*4 {
			t.Errorf("%s: root shared hits after = %d, want at least 20%% fewer than before = %d",
				mode, after.rootHit, before.rootHit)
		}
		if after.tempWritten > before.tempWritten {
			t.Errorf("%s: temp written blocks regressed: after=%d > before=%d",
				mode, after.tempWritten, before.tempWritten)
		}
		if afterMs >= beforeMs {
			t.Errorf("%s: median execution time after = %.3f ms, want strictly faster than before = %.3f ms",
				mode, afterMs, beforeMs)
		}
	}
}
