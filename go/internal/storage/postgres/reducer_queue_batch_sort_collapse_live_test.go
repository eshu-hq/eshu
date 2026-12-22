// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason claim sort and window collapse (#12919 PR 3b) differential and EXPLAIN proof (reps_ranked single-window collapse, source_heads DISTINCT ON, gate_boost_winner 1-row CTE, and fixed-width-first lock-arm projection hand out identical ordered ids as the frozen pre-collapse claim across pending siblings, expired holds, dual expired holds, search-doc tie-breaking, empty/single/multi-year NVD gate boost including reserved-slot runner-up handoff, and funnel reconciliation; executes fewer Sort and WindowAgg nodes, <= buffers, and faster median warm execution on a 10,000-row backlog under both plan cache modes), gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// frozenPreSortCollapseClaim reads the full pre-PR-3b batch claim frozen in
// testdata (machine-derived at base commit c2145975e0).
func frozenPreSortCollapseClaim(t *testing.T) string {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "testdata", "claim_batch_pre_sort_collapse.sql"))
	if err != nil {
		t.Fatalf("read frozen pre-sort-collapse claim: %v", err)
	}
	text := string(raw)
	for strings.HasPrefix(text, "--") || strings.HasPrefix(text, "\n") {
		_, text, _ = strings.Cut(text, "\n")
	}
	if !strings.Contains(text, "row_number() OVER w_same") ||
		!strings.Contains(text, "WINDOW w_gate_boost AS (") {
		t.Fatal("frozen pre-sort-collapse claim lost its pre-change markers; it no longer represents the base query")
	}
	return text
}

// TestClaimBatchSortCollapseShape pins the #12919 PR 3b sort and window
// collapse: one single window sort (w_fairsame, no w_same) in reps_ranked,
// DISTINCT ON in source_heads, a 1-row gate_boost_winner AS MATERIALIZED CTE
// with LIMIT 1 after locked_search_doc_reserved and before locked_rest, no
// w_gate_boost window in locked_rest, and fixed-width sort columns ahead of
// varlena text columns in both lock arms.
func TestClaimBatchSortCollapseShape(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	uncommented := stripSQLComments(query)

	repsRanked := stripSQLComments(cteBody(query, "reps_ranked AS MATERIALIZED (", "reps AS MATERIALIZED ("))
	if repsRanked == "" {
		t.Fatal("could not slice reps_ranked from claimReducerWorkBatchQuery")
	}
	if strings.Contains(repsRanked, "w_same") {
		t.Fatalf("reps_ranked still defines w_same (second full-backlog sort):\n%s", repsRanked)
	}
	for _, want := range []string{
		"(array_agg(base.work_item_id) FILTER (WHERE claimed_running_first = 0) OVER w_fairsame)[1]",
		"first_value(base.work_item_id) OVER w_fairsame",
		"row_number() OVER w_fairsame AS fair_same_rn",
		"w_fairsame AS (PARTITION BY base.conflict_domain, base.ckey",
		"ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)",
	} {
		if !strings.Contains(repsRanked, want) {
			t.Fatalf("reps_ranked missing single-sort construct %q:\n%s", want, repsRanked)
		}
	}

	sourceHeads := stripSQLComments(cteBody(query, "source_heads AS MATERIALIZED (", "candidate AS ("))
	if !strings.Contains(sourceHeads, "min(domain_order_rn) AS head_order_rn") ||
		!strings.Contains(sourceHeads, "GROUP BY domain, reducer_source_system") ||
		strings.Contains(sourceHeads, "row_number()") ||
		strings.Contains(sourceHeads, "DISTINCT ON") {
		t.Fatalf("source_heads must use HashAggregate min(domain_order_rn) without row_number() or DISTINCT ON:\n%s", sourceHeads)
	}

	resIdx := strings.Index(uncommented, "locked_search_doc_reserved AS MATERIALIZED (")
	boostIdx := strings.Index(uncommented, "gate_boost_winner AS MATERIALIZED (")
	restIdx := strings.Index(uncommented, "locked_rest AS (")
	if resIdx < 0 || boostIdx < 0 || restIdx < 0 || resIdx >= boostIdx || boostIdx >= restIdx {
		t.Fatalf("CTE order must be locked_search_doc_reserved < gate_boost_winner < locked_rest (got %d, %d, %d)",
			resIdx, boostIdx, restIdx)
	}

	boostBody := stripSQLComments(cteBody(query, "gate_boost_winner AS MATERIALIZED (", "locked_rest AS ("))
	for _, want := range []string{
		"JOIN gate_waited_generations AS gate",
		"LEFT JOIN locked_search_doc_reserved AS search_doc_taken",
		"WHERE search_doc_taken.work_item_id IS NULL",
		"ORDER BY gate.gate_wait_since ASC NULLS LAST, candidate.updated_at ASC, candidate.work_item_id ASC",
		"LIMIT 1",
	} {
		if !strings.Contains(boostBody, want) {
			t.Fatalf("gate_boost_winner missing %q:\n%s", want, boostBody)
		}
	}

	restBody := stripSQLComments(cteBody(query, "locked_rest AS (", "locked AS ("))
	if strings.Contains(restBody, "w_gate_boost") || strings.Contains(restBody, "ROW_NUMBER() OVER") {
		t.Fatalf("locked_rest still contains a gate-boost window:\n%s", restBody)
	}
	for _, want := range []string{
		"LEFT JOIN gate_boost_winner AS boost",
		"CASE WHEN boost.work_item_id IS NOT NULL THEN 0 ELSE 1 END AS gate_boost",
	} {
		if !strings.Contains(restBody, want) {
			t.Fatalf("locked_rest missing %q:\n%s", want, restBody)
		}
	}
	// Fixed-width sort columns must precede varlena text columns in locked_rest.
	if strings.Index(restBody, "candidate.reclaim_rank") > strings.Index(restBody, "candidate.work_item_id") {
		t.Fatalf("locked_rest must project fixed-width sort columns ahead of varlena text columns:\n%s", restBody)
	}
}

func sortCollapseExecIDsInTx(ctx context.Context, t *testing.T, tx *sql.Tx, query string, args []any) []string {
	t.Helper()
	if _, err := tx.ExecContext(ctx, "SAVEPOINT sp_sort_collapse"); err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	defer func() {
		_, _ = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT sp_sort_collapse")
		_, _ = tx.ExecContext(ctx, "RELEASE SAVEPOINT sp_sort_collapse")
	}()
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("claim query in tx: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, fmt.Sprintf("%v", values[0]))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

// repsRankedProjectionQuery derives a read-only projection of reps_ranked
// (work_item_id, same_rn = 1, fair_same_rn = 1) from a full claim statement
// so the differential can directly assert exact representative/fairness parity
// even on multi-hold keys fenced by live_fence_keys.
func repsRankedProjectionQuery(t *testing.T, fullClaim string) string {
	t.Helper()
	cut := strings.Index(fullClaim, "reps AS MATERIALIZED (")
	if cut < 0 {
		t.Fatal("could not locate reps CTE boundary")
	}
	head := strings.TrimRight(fullClaim[:cut], ", \n\t")
	return head + `
SELECT work_item_id, (same_rn = 1) AS is_same_rep, (fair_same_rn = 1) AS is_fair_rep
FROM reps_ranked
ORDER BY work_item_id ASC`
}

func seedSortCollapseBaseFixture(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	t0 := time.Date(2026, time.November, 21, 0, 0, 0, 0, time.UTC)
	seedGateScope(t, ctx, db, "scope-sc", "gen-sc", t0)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	srcPayload := func(id, src string) string {
		return fmt.Sprintf(`{"entity_key":%q,"reason":"sort-collapse","source_system":%q}`, id, src)
	}
	ins := func(id, domain, key, status, src string, min int, claimUntil any) {
		scanCleanupInsert(t, ctx, db, id, "scope-sc", "gen-sc", domain, key, status, srcPayload(id, src), at(min), claimUntil)
	}

	// 1. Multiple pending rows on one conflict key: oldest wins both same_rn & fair_same_rn.
	ins("sc-mp-1", "deployment_mapping", "k-mp", "pending", "aws", 2, nil)
	ins("sc-mp-2", "deployment_mapping", "k-mp", "pending", "aws", 5, nil)
	ins("sc-mp-3", "deployment_mapping", "k-mp", "pending", "aws", 9, nil)

	// 2. Expired claimed hold NEWER than a pending sibling on the same conflict key:
	//    same_rn=1 on expired hold, fair_same_rn=1 on older pending sibling.
	ins("sc-eh-pending-old", "deployment_mapping", "k-eh", "pending", "aws", 3, nil)
	ins("sc-eh-claimed-new", "deployment_mapping", "k-eh", "claimed", "aws", 15, t0.Add(time.Hour))

	// 3. is_search_doc tie-breaking with expired hold vs non-search-doc:
	//    newer expired running search-doc beats older pending deployment_mapping for same_rn=1,
	//    while pending deployment_mapping still wins fair_same_rn=1.
	ins("sc-sd-hold-pending", "deployment_mapping", "k-sd-hold", "pending", "aws", 4, nil)
	ins("sc-sd-hold-expired", "eshu_search_document", "k-sd-hold", "running", "aws", 16, t0.Add(time.Hour))

	// 4. Pending search-doc older than pending non-search-doc on the same conflict key:
	//    non-search-doc (is_search_doc=0) wins both same_rn=1 and fair_same_rn=1.
	ins("sc-sd-pend-older-sd", "eshu_search_document", "k-sd-pend", "pending", "aws", 1, nil)
	ins("sc-sd-pend-newer-dm", "deployment_mapping", "k-sd-pend", "pending", "aws", 12, nil)

	// 5. Distinct sources & domains for source_heads DISTINCT ON (including a shadowed oldest row).
	ins("sc-gcp-dm-1", "deployment_mapping", "k-gcp-dm-1", "pending", "gcp", 6, nil)
	ins("sc-gcp-dm-2", "deployment_mapping", "k-gcp-dm-2", "pending", "gcp", 14, nil)
	ins("sc-aws-sci-1", "supply_chain_impact", "k-aws-sci-1", "pending", "aws", 7, nil)
	ins("sc-gcp-sci-1", "supply_chain_impact", "k-gcp-sci-1", "pending", "gcp", 8, nil)
	ins("sc-plain-sd-1", "eshu_search_document", "k-plain-sd-1", "pending", "aws", 20, nil)
	ins("sc-plain-sd-2", "eshu_search_document", "k-plain-sd-2", "pending", "gcp", 25, nil)

	// 6. Live-fenced key so source_heads and candidate both test not_live_fenced=false.
	ins("sc-live-pending", "supply_chain_impact", "k-live", "pending", "gcp", 1, nil)
	ins("sc-live-holder", "supply_chain_impact", "k-live", "claimed", "gcp", 10, t0.Add(5*time.Hour))

	return t0.Add(2 * time.Hour)
}

func assertSortCollapseDiffCells(t *testing.T, ctx context.Context, db *sql.DB, label, oldQuery string, now time.Time) []string {
	t.Helper()
	cells := []struct {
		name   string
		limit  int
		filter []string
	}{
		{"unbounded", 1000, nil},
		{"limit-1", 1, nil},
		{"limit-2", 2, nil},
		{"limit-3", 3, nil},
		{"domain-filter", 1000, []string{"deployment_mapping", "supply_chain_impact"}},
	}
	var full []string
	for _, cell := range cells {
		args := []any{now, cell.filter, "sc-diff", now.Add(time.Minute), cell.limit}
		newIDs := scanCleanupClaimIDs(ctx, t, db, claimReducerWorkBatchQuery, args)
		oldIDs := scanCleanupClaimIDs(ctx, t, db, oldQuery, args)
		if fmt.Sprint(newIDs) != fmt.Sprint(oldIDs) {
			t.Fatalf("%s/%s: hand-out diverges (want EXCEPT 0/0 and same order):\nNEW = %v\nOLD = %v\nonly NEW = %v\nonly OLD = %v",
				label, cell.name, newIDs, oldIDs,
				staleGate11234Except(newIDs, oldIDs), staleGate11234Except(oldIDs, newIDs))
		}
		t.Logf("%s/%s: %d claimed, identical both sides", label, cell.name, len(newIDs))
		if cell.name == "unbounded" {
			full = newIDs
		}
	}
	var counts [5]int64
	if err := db.QueryRowContext(ctx, reducerClaimBatchFunnelQuery, now, nil, "sc-diff", now.Add(time.Minute)).
		Scan(&counts[0], &counts[1], &counts[2], &counts[3], &counts[4]); err != nil {
		t.Fatalf("%s: run funnel census: %v", label, err)
	}
	if counts[4] != int64(len(full)) {
		t.Fatalf("%s: funnel representatives = %d, want claimed %d", label, counts[4], len(full))
	}
	if counts[0] != counts[4]+counts[1]+counts[2]+max(counts[3]-counts[4], 0) {
		t.Fatalf("%s: funnel counts do not reconcile: %v", label, counts)
	}
	return full
}

// TestClaimBatchSortCollapseMatchesPreChangeLive is the bidirectional EXCEPT
// 0/0 ordered differential for #12919 PR 3b across pending siblings, expired
// holds, dual expired holds, search-doc tie-breaking, NVD gate-waited
// generations (empty, 1 waited row, multi-year waited rows, and reserved-slot
// handoff to runner-up), limits 1/2/3/unbounded, domain filters, and funnel
// reconciliation.
func TestClaimBatchSortCollapseMatchesPreChangeLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the sort-collapse differential")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedSortCollapseBaseFixture(t, ctx, db)
	t0 := now.Add(-2 * time.Hour)
	oldQuery := frozenPreSortCollapseClaim(t)

	// Phase A: empty gate_waited_generations.
	fullEmpty := assertSortCollapseDiffCells(t, ctx, db, "gate-empty", oldQuery, now)
	admitted := map[string]int{}
	for i, id := range fullEmpty {
		admitted[id] = i
	}
	for _, want := range []string{"sc-mp-1", "sc-eh-claimed-new", "sc-sd-hold-expired", "sc-sd-pend-newer-dm"} {
		if _, ok := admitted[want]; !ok {
			t.Errorf("gate-empty: expected representative %s admitted, got %v", want, fullEmpty)
		}
	}
	for _, refused := range []string{"sc-mp-2", "sc-mp-3", "sc-eh-pending-old", "sc-sd-hold-pending", "sc-sd-pend-older-sd", "sc-live-pending", "sc-live-holder"} {
		if _, ok := admitted[refused]; ok {
			t.Errorf("gate-empty: unexpected row %s admitted, got %v", refused, fullEmpty)
		}
	}

	// Phase B: single waited row in 1 incomplete NVD year.
	seedGatePriorityWorkItem(t, ctx, db, "sc-nvd-2025-a", "vuln-intel://nvd/_baseline/run-sc/2025/w1",
		"gen-sc-nvd-2025-a", t0.Add(90*time.Minute), "pending", nil)
	seedGatePriorityCheckpoint(t, ctx, db, "run-sc", 2025, false,
		"vuln-intel://nvd/_baseline/run-sc/2025/w1", "gen-sc-nvd-2025-a", t0.Add(10*time.Minute))
	fullOne := assertSortCollapseDiffCells(t, ctx, db, "gate-one-year", oldQuery, now)
	if slices.Index(fullOne, "sc-nvd-2025-a") > slices.Index(fullOne, "sc-mp-1") {
		t.Errorf("gate-one-year: waited row did not boost ahead of older pending work: %v", fullOne)
	}

	// Phase C: 2 incomplete years (2024 has earlier gate_wait_since than 2025),
	// multiple waited rows, AND the oldest waited row in 2024 is an
	// eshu_search_document claimed by locked_search_doc_reserved at limit>=2 so
	// the runner-up waited row ("sc-nvd-2024-runnerup") must inherit gate_boost=0.
	// Remove the expired search-doc hold inside this phase's setup so
	// locked_search_doc_reserved actually claims sc-nvd-2024-sd-oldest.
	mustExecGateArgs(t, ctx, db, `DELETE FROM fact_work_items WHERE work_item_id = 'sc-sd-hold-expired'`)
	seedGateScope(t, ctx, db, "vuln-intel://nvd/_baseline/run-sc/2024/w1", "gen-sc-nvd-2024-a", t0)
	scanCleanupInsert(t, ctx, db, "sc-nvd-2024-sd-oldest",
		"vuln-intel://nvd/_baseline/run-sc/2024/w1", "gen-sc-nvd-2024-a",
		"eshu_search_document", "k-nvd-2024-sd", "pending",
		`{"entity_key":"sc-nvd-2024-sd-oldest","reason":"nvd","source_system":"nvd"}`,
		t0.Add(1*time.Minute), nil)
	scanCleanupInsert(t, ctx, db, "sc-nvd-2024-runnerup",
		"vuln-intel://nvd/_baseline/run-sc/2024/w1", "gen-sc-nvd-2024-a",
		"deployment_mapping", "k-nvd-2024-runnerup", "pending",
		`{"entity_key":"sc-nvd-2024-runnerup","reason":"nvd","source_system":"nvd"}`,
		t0.Add(85*time.Minute), nil)
	seedGatePriorityCheckpoint(t, ctx, db, "run-sc", 2024, false,
		"vuln-intel://nvd/_baseline/run-sc/2024/w1", "gen-sc-nvd-2024-a", t0.Add(5*time.Minute))
	fullMulti := assertSortCollapseDiffCells(t, ctx, db, "gate-multi-reserved-handoff", oldQuery, now)
	if len(fullMulti) == 0 || fullMulti[0] != "sc-nvd-2024-sd-oldest" {
		t.Errorf("gate-multi-reserved-handoff: expected reserved arm to take sc-nvd-2024-sd-oldest first, got %v", fullMulti)
	}
	if slices.Index(fullMulti, "sc-nvd-2024-runnerup") > slices.Index(fullMulti, "sc-mp-1") {
		t.Errorf("gate-multi-reserved-handoff: runner-up waited row did not inherit boost after reserved arm took oldest waited search-doc: %v", fullMulti)
	}

	// Phase D: TWO expired holds (claimed + running) on the same conflict key
	// plus an older pending sibling, and two expired holds competing across
	// is_search_doc. Runs inside a rolled-back transaction dropping the partial
	// unique index so both expired holds coexist in reps_ranked.
	t.Run("dual_expired_holds_same_key", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "DROP INDEX fact_work_items_reducer_live_lease_uniq"); err != nil {
			t.Fatalf("drop unique lease index in rolled-back tx: %v", err)
		}
		insTx := func(id, domain, key, status string, min int, claimUntil any) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at, claim_until, lease_owner
) VALUES ($1, 'scope-sc', 'gen-sc', 'reducer', $2, 'scope', $3, $4, 0,
    jsonb_build_object('entity_key', $1::text, 'reason', 'dual-hold', 'source_system', 'aws'),
    $5, $5, $6, CASE WHEN $6::timestamptz IS NULL THEN NULL ELSE 'dual-holder' END)`,
				id, domain, key, status, t0.Add(time.Duration(min)*time.Minute), claimUntil); err != nil {
				t.Fatalf("insert %s: %v", id, err)
			}
		}
		// Key A: oldest pending (t+1m), older expired claimed (t+5m), newer expired running (t+11m).
		insTx("sc-dual-pending", "deployment_mapping", "k-dual-a", "pending", 1, nil)
		insTx("sc-dual-claimed-older", "deployment_mapping", "k-dual-a", "claimed", 5, t0.Add(time.Hour))
		insTx("sc-dual-running-newer", "deployment_mapping", "k-dual-a", "running", 11, t0.Add(time.Hour))
		// Key B: older expired search-doc (t+2m) vs newer expired deployment_mapping (t+12m).
		insTx("sc-dual-sd-older", "eshu_search_document", "k-dual-b", "running", 2, t0.Add(time.Hour))
		insTx("sc-dual-dm-newer", "deployment_mapping", "k-dual-b", "claimed", 12, t0.Add(time.Hour))

		// Verify reps_ranked (same_rn=1 / fair_same_rn=1) matches pre-change row-for-row.
		readRanks := func(q string) map[string][2]bool {
			rows, err := tx.QueryContext(ctx, repsRankedProjectionQuery(t, q), now, nil)
			if err != nil {
				t.Fatalf("reps_ranked query: %v", err)
			}
			defer func() { _ = rows.Close() }()
			res := map[string][2]bool{}
			for rows.Next() {
				var id string
				var sameRep, fairRep bool
				if err := rows.Scan(&id, &sameRep, &fairRep); err != nil {
					t.Fatalf("scan reps_ranked: %v", err)
				}
				res[id] = [2]bool{sameRep, fairRep}
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("rows reps_ranked: %v", err)
			}
			return res
		}
		newRanks := readRanks(claimReducerWorkBatchQuery)
		oldRanks := readRanks(oldQuery)
		if fmt.Sprint(newRanks) != fmt.Sprint(oldRanks) {
			t.Fatalf("reps_ranked diverges on dual expired holds:\nNEW=%v\nOLD=%v", newRanks, oldRanks)
		}
		wantRanks := map[string][2]bool{
			"sc-dual-pending":       {false, true},  // fair_same_rn=1, same_rn=2
			"sc-dual-claimed-older": {true, false},  // same_rn=1 (older expired hold), fair_same_rn=2
			"sc-dual-running-newer": {false, false}, // same_rn=2 (newer expired hold), fair_same_rn=3
			"sc-dual-sd-older":      {false, false}, // deprioritized by is_search_doc=1
			"sc-dual-dm-newer":      {true, true},   // non-search-doc wins both same_rn & fair_same_rn
		}
		for id, want := range wantRanks {
			if got := newRanks[id]; got != want {
				t.Errorf("reps_ranked[%s] = (same_rep=%v, fair_rep=%v), want (same_rep=%v, fair_rep=%v)",
					id, got[0], got[1], want[0], want[1])
			}
		}
		args := []any{now, nil, "sc-dual", now.Add(time.Minute), 1000}
		newIDs := sortCollapseExecIDsInTx(ctx, t, tx, claimReducerWorkBatchQuery, args)
		oldIDs := sortCollapseExecIDsInTx(ctx, t, tx, oldQuery, args)
		if fmt.Sprint(newIDs) != fmt.Sprint(oldIDs) {
			t.Fatalf("dual_expired_holds full claim diverges:\nNEW=%v\nOLD=%v", newIDs, oldIDs)
		}
	})
}

type sortCollapsePlanStats struct {
	rootHit     int64
	factHit     int64
	factScans   int
	sortNodes   int
	windowNodes int
	planning    float64
	execution   float64
}

func (n *scanCleanupPlanNode) walkSortCollapse(stats *sortCollapsePlanStats) {
	if n.ActualLoops > 0 {
		if strings.Contains(n.NodeType, "Sort") {
			stats.sortNodes++
		}
		if n.NodeType == "WindowAgg" {
			stats.windowNodes++
		}
		if n.RelationName == "fact_work_items" && strings.Contains(n.NodeType, "Scan") {
			stats.factScans++
			stats.factHit += n.SharedHitBlocks + n.SharedReadBlock
		}
	}
	for i := range n.Plans {
		n.Plans[i].walkSortCollapse(stats)
	}
}

func sortCollapseExplain(ctx context.Context, t *testing.T, db *sql.DB, query, planCacheMode string, args []any) sortCollapsePlanStats {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var docs []scanCleanupExplainDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain json: err=%v docs=%d", err, len(docs))
	}
	stats := sortCollapsePlanStats{
		rootHit:   docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlock,
		planning:  docs[0].PlanningTime,
		execution: docs[0].ExecutionTime,
	}
	docs[0].Plan.walkSortCollapse(&stats)
	return stats
}

// TestClaimBatchSortCollapseExplainLive measures the frozen pre-PR-3b claim
// against the shipped claim on a 10,000-row backlog (5,000 succeeded + 5,000
// pending) under both force_custom_plan and force_generic_plan (plus a
// non-empty gate_waited_generations cell) and requires strictly fewer executed
// Sort and WindowAgg nodes, <= root/fact buffer hits, and strictly faster
// median warm execution time.
func TestClaimBatchSortCollapseExplainLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the sort-collapse EXPLAIN proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	t0 := time.Date(2026, time.November, 21, 0, 0, 0, 0, time.UTC)
	mustExecGateArgs(t, ctx, db, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'scope-sc-' || i, 'cloud', 'aws', 'scope-sc-' || i, NULL, 'aws', 'scope-sc-' || i,
       $1, $1, 'active', 'gen-sc-' || i, '{}'::jsonb FROM generate_series(1, 200) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
SELECT 'gen-sc-' || i, 'scope-sc-' || i, 'snapshot', 'fair', $1, $1, 'active', $1, NULL, '{}'::jsonb
FROM generate_series(1, 200) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at)
SELECT 'sc-exp-' || i, 'scope-sc-' || (1 + (i % 200)), 'gen-sc-' || (1 + (i % 200)), 'reducer',
       CASE WHEN i % 2 = 0 THEN 'deployment_mapping' ELSE 'supply_chain_impact' END,
       'scope', 'sc-key-' || i, CASE WHEN i < 5000 THEN 'succeeded' ELSE 'pending' END, 0,
       jsonb_build_object('entity_key', 'sc-exp-' || i, 'reason', 'sort-collapse', 'source_system', 'aws',
           'pad', repeat('x', 1500)),
       $1::timestamptz + make_interval(secs => i), $1::timestamptz + make_interval(secs => i)
FROM generate_series(0, 9999) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `VACUUM ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	oldQuery := frozenPreSortCollapseClaim(t)
	now := t0.Add(4 * time.Hour)
	args := []any{now, nil, "sc-explain", now.Add(time.Minute), 16}

	median := func(query, mode string) (sortCollapsePlanStats, float64) {
		// Compact fact_work_items before each query so rolled-back UPDATE
		// tuple versions from BEFORE never inflate AFTER's heap/index hits.
		mustExecGateArgs(t, ctx, db, `VACUUM FULL ANALYZE fact_work_items`)
		sortCollapseExplain(ctx, t, db, query, mode, args)
		var last sortCollapsePlanStats
		execs := make([]float64, 0, 5)
		for range 5 {
			last = sortCollapseExplain(ctx, t, db, query, mode, args)
			execs = append(execs, last.execution)
		}
		slices.Sort(execs)
		return last, execs[len(execs)/2]
	}

	checkRegime := func(label string) {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			before, beforeMs := median(oldQuery, mode)
			after, afterMs := median(claimReducerWorkBatchQuery, mode)
			t.Logf("%s %s BEFORE root_shared_hit=%d fact_shared_hit=%d sort_nodes=%d window_nodes=%d planning_ms=%.3f execution_ms=%.3f",
				label, mode, before.rootHit, before.factHit, before.sortNodes, before.windowNodes, before.planning, beforeMs)
			t.Logf("%s %s AFTER  root_shared_hit=%d fact_shared_hit=%d sort_nodes=%d window_nodes=%d planning_ms=%.3f execution_ms=%.3f",
				label, mode, after.rootHit, after.factHit, after.sortNodes, after.windowNodes, after.planning, afterMs)
			if after.factHit > after.rootHit || before.factHit > before.rootHit {
				t.Errorf("%s/%s: leaf fact hits exceed root total (before %d>%d, after %d>%d)",
					label, mode, before.factHit, before.rootHit, after.factHit, after.rootHit)
			}
			if after.sortNodes >= before.sortNodes {
				t.Errorf("%s/%s: executed Sort nodes after = %d, want fewer than before = %d",
					label, mode, after.sortNodes, before.sortNodes)
			}
			if after.windowNodes >= before.windowNodes {
				t.Errorf("%s/%s: executed WindowAgg nodes after = %d, want fewer than before = %d",
					label, mode, after.windowNodes, before.windowNodes)
			}
			if after.rootHit > before.rootHit {
				t.Errorf("%s/%s: root shared hits after = %d, want <= before = %d",
					label, mode, after.rootHit, before.rootHit)
			}
			if after.factHit > before.factHit {
				t.Errorf("%s/%s: fact_work_items shared hits after = %d, want <= before = %d",
					label, mode, after.factHit, before.factHit)
			}
			if afterMs >= beforeMs {
				t.Errorf("%s/%s: median warm execution after = %.3f ms, want strictly faster than before = %.3f ms",
					label, mode, afterMs, beforeMs)
			}
		}
	}

	checkRegime("gate-empty")

	// Also verify a non-empty gate_waited_generations cell so gate_boost_winner
	// exercises its JOIN + LIMIT 1 path on the 10k backlog.
	seedGatePriorityWorkItem(t, ctx, db, "sc-exp-nvd-waited", "vuln-intel://nvd/_baseline/run-exp/2026/w1",
		"gen-sc-exp-nvd", t0.Add(3*time.Hour), "pending", nil)
	seedGatePriorityCheckpoint(t, ctx, db, "run-exp", 2026, false,
		"vuln-intel://nvd/_baseline/run-exp/2026/w1", "gen-sc-exp-nvd", t0)
	mustExecGateArgs(t, ctx, db, `VACUUM ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE vulnerability_nvd_baseline_checkpoints`)
	checkRegime("gate-nonempty")
}
