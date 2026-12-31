// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason claim CTE scan-cleanup differential and EXPLAIN proof (the shipped claim hands out the identical ordered ids as the frozen pre-cleanup claim across single and multi-requirement readiness, the observability exemption, stale fan-out spares, live fences, the reserved search-doc slot at limits 1 and 2, and the NVD gate boost, and reads fewer fact_work_items buffers on a 10,000-row backlog under both plan cache modes), gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// frozenPreScanCleanupClaim reads the full pre-change batch claim frozen in
// testdata (machine-derived at the base commit; see that file's header).
func frozenPreScanCleanupClaim(t *testing.T) string {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "testdata", "claim_batch_pre_scan_cleanup.sql"))
	if err != nil {
		t.Fatalf("read frozen pre-cleanup claim: %v", err)
	}
	text := string(raw)
	for strings.HasPrefix(text, "--") || strings.HasPrefix(text, "\n") {
		_, text, _ = strings.Cut(text, "\n")
	}
	if !strings.Contains(text, "FROM fact_work_items AS work") ||
		!strings.Contains(text, "true AS projector_ok") {
		t.Fatal("frozen pre-cleanup claim lost its pre-change markers; it no longer represents the base query")
	}
	return text
}

// TestClaimBatchScanCleanupShape pins the scan-cleanup structure: one narrow
// active scan ahead of the stale gate, readiness as two bounded LEFT JOINs
// in base, no dead gate columns, the live fence read from
// reps.not_live_fenced, and locked_fenced fed by candidate-carried keys.
func TestClaimBatchScanCleanupShape(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	// The dead constant gate columns stay deleted from both statements.
	for name, q := range map[string]string{"claim": query, "funnel": reducerClaimBatchFunnelQuery} {
		if strings.Contains(stripSQLComments(q), "true AS ") {
			t.Fatalf("%s still projects a constant-true gate column", name)
		}
	}
	activeIdx := strings.Index(query, "active_reducer_work AS MATERIALIZED (")
	staleIdx := strings.Index(query, "stale_gate_rows AS MATERIALIZED (")
	if activeIdx < 0 || staleIdx < 0 || activeIdx > staleIdx {
		t.Fatal("active_reducer_work must be declared ahead of stale_gate_rows")
	}
	if got := strings.Count(query, "active_reducer_work AS MATERIALIZED ("); got != 1 {
		t.Fatalf("active_reducer_work declared %d times, want 1", got)
	}
	staleRows := cteBody(query, "stale_gate_rows AS MATERIALIZED (", "stale_reducer_candidates AS MATERIALIZED (")
	if !strings.Contains(staleRows, "FROM active_reducer_work AS work") ||
		strings.Contains(staleRows, "FROM fact_work_items") {
		t.Fatalf("stale_gate_rows must read active_reducer_work, not fact_work_items:\n%s", staleRows)
	}
	if !strings.Contains(staleRows, "AND work.status IN ('pending', 'retrying')") {
		t.Fatalf("stale_gate_rows lost its pending/retrying filter:\n%s", staleRows)
	}
	base := cteBody(query, "base AS MATERIALIZED (", "reps_ranked AS MATERIALIZED (")
	if !strings.Contains(base, ReducerClaimBatchReadinessJoinsSQL()) {
		t.Fatalf("base does not carry the readiness joins verbatim:\n%s", base)
	}
	if !strings.Contains(base, "(readiness_req.domain IS NULL OR readiness_phase.ready IS TRUE) AS readiness_ok") {
		t.Fatalf("base readiness_ok is not the join-form gate:\n%s", base)
	}
	if !strings.Contains(base, "FROM active_reducer_work AS w") {
		t.Fatalf("base must read active_reducer_work as w:\n%s", base)
	}
	if got := strings.Count(query, "AND reps.not_live_fenced"); got != 2 {
		t.Fatalf("source_heads and candidate must each read reps.not_live_fenced once, got %d", got)
	}
	if strings.Contains(stripSQLComments(query), "FROM live_fence_keys\n              WHERE live_fence_keys.conflict_domain") {
		t.Fatal("a redundant live_fence_keys anti-join remains in source_heads or candidate")
	}
	candidate := cteBody(query, "candidate AS (", "gate_waited_generations AS")
	for _, want := range []string{"reps.conflict_domain AS conflict_domain", "reps.ckey AS ckey"} {
		if !strings.Contains(candidate, want) {
			t.Fatalf("candidate must carry %q into the lock arms:\n%s", want, candidate)
		}
	}
	fenced := cteBody(query, "locked_fenced AS MATERIALIZED (", "claimed AS (")
	if strings.Contains(stripSQLComments(fenced), "fact_work_items") {
		t.Fatalf("locked_fenced still joins fact_work_items:\n%s", fenced)
	}
	if !strings.Contains(fenced, "locked.conflict_domain") || !strings.Contains(fenced, "locked.ckey") {
		t.Fatalf("locked_fenced must read the carried keys from locked:\n%s", fenced)
	}
}

// TestReducerClaimReadinessDomainsAreUniquePerDomain pins the invariant
// base's join-form readiness gate rests on: reducer_claim_readiness_domains
// carries exactly one row per domain, so LEFT JOIN ... ON domain matches at
// most one row and can never multiply an active work row. A second gate
// class for one domain would silently duplicate base rows (and claims), so
// it must fail here first and force the gate back to anti-join form.
func TestReducerClaimReadinessDomainsAreUniquePerDomain(t *testing.T) {
	t.Parallel()

	rows := regexp.MustCompile(`\('([a-z0-9_]+)',\s*'([a-z0-9_]+)'`).
		FindAllStringSubmatch(reducerClaimReadinessDomainsSQL(), -1)
	if len(rows) == 0 {
		t.Fatal("no readiness domain rows parsed; the VALUES shape changed")
	}
	seen := make(map[string]string, len(rows))
	for _, row := range rows {
		domain, gateClass := row[1], row[2]
		if prev, dup := seen[domain]; dup {
			t.Fatalf("domain %q has two gate classes (%q, %q): base LEFT JOIN readiness would multiply rows", domain, prev, gateClass)
		}
		seen[domain] = gateClass
	}
	if _, gated := seen[string(reducercontract.DomainSupplyChainImpact)]; gated {
		t.Fatal("supply_chain_impact became readiness-gated: active_reducer_work's payload CASE would drop its entity_key and reason")
	}
}

// scanCleanupClaimIDs runs one full claim statement in a rolled-back
// transaction and returns the claimed work item ids in hand-out order.
func scanCleanupClaimIDs(ctx context.Context, t *testing.T, db *sql.DB, query string, args []any) []string {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("claim query: %v", err)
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

func scanCleanupInsert(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID, domain, key, status, payload string, updatedAt time.Time, claimUntil any) {
	t.Helper()
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at, claim_until, lease_owner
) VALUES ($1, $2, $3, 'reducer', $4, 'scope', $5, $6, 0, $7::jsonb, $8, $8, $9,
    CASE WHEN $9::timestamptz IS NULL THEN NULL ELSE 'cleanup-holder' END)`,
		id, scopeID, genID, domain, key, status, payload, updatedAt, claimUntil)
}

func scanCleanupPhase(t *testing.T, ctx context.Context, db *sql.DB, scopeID, unit, genID, keyspace string, at time.Time) {
	t.Helper()
	mustExecGateArgs(t, ctx, db, `INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
) VALUES ($1, $2, $3, $3, $4, 'canonical_nodes_committed', $5, $5)`,
		scopeID, unit, genID, keyspace, at)
}

// seedScanCleanupFixture plants one row per behavior the cleanup must keep
// identical and returns the claim clock.
func seedScanCleanupFixture(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	t0 := time.Date(2026, time.November, 20, 0, 0, 0, 0, time.UTC)
	seedGateScope(t, ctx, db, "scope-clean", "gen-clean", t0)
	// Older superseded generation for the stale rows.
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ('gen-clean-old', 'scope-clean', 'snapshot', 'fair', $1, $1, 'superseded', $1, $2, '{}'::jsonb)`,
		t0.Add(-time.Hour), t0)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	plain := func(id string) string {
		return fmt.Sprintf(`{"entity_key":%q,"reason":"cleanup","source_system":"aws"}`, id)
	}
	ins := func(id, gen, domain, key string, min int) {
		scanCleanupInsert(t, ctx, db, id, "scope-clean", gen, domain, key, "pending", plain(id), at(min), nil)
	}
	ins("clean-plain-old", "gen-clean", "deployment_mapping", "k-plain-old", 1)
	ins("clean-plain-new", "gen-clean", "deployment_mapping", "k-plain-new", 50)
	// Single-requirement readiness: ready vs missing.
	ins("clean-aws-ready", "gen-clean", "aws_relationship_materialization", "k-aws-ready", 2)
	scanCleanupPhase(t, ctx, db, "scope-clean", "clean-aws-ready", "gen-clean", "cloud_resource_uid", t0)
	ins("clean-aws-blocked", "gen-clean", "aws_relationship_materialization", "k-aws-blocked", 3)
	// Multi-requirement security-group readiness: partial (1 of 3) vs full.
	ins("clean-sg-partial", "gen-clean", "security_group_reachability_materialization", "k-sg-partial", 4)
	scanCleanupPhase(t, ctx, db, "scope-clean", "clean-sg-partial", "gen-clean", "security_group_rule_uid", t0)
	ins("clean-sg-full", "gen-clean", "security_group_reachability_materialization", "k-sg-full", 5)
	for _, ks := range []string{"security_group_rule_uid", "security_group_endpoint_uid", "cloud_resource_uid"} {
		scanCleanupPhase(t, ctx, db, "scope-clean", "clean-sg-full", "gen-clean", ks, t0)
	}
	// Multi-requirement ec2 scope-prefix readiness needs its own scope: the
	// gate unit is the scope, so partial and full cannot share one.
	seedGateScope(t, ctx, db, "scope-clean-ec2p", "gen-clean-ec2p", t0)
	seedGateScope(t, ctx, db, "scope-clean-ec2f", "gen-clean-ec2f", t0)
	scanCleanupInsert(t, ctx, db, "clean-ec2-partial", "scope-clean-ec2p", "gen-clean-ec2p",
		"ec2_uses_profile_materialization", "k-ec2-partial", "pending", plain("clean-ec2-partial"), at(6), nil)
	scanCleanupPhase(t, ctx, db, "scope-clean-ec2p", "ec2_instance_node_materialization:scope-clean-ec2p", "gen-clean-ec2p", "cloud_resource_uid", t0)
	scanCleanupInsert(t, ctx, db, "clean-ec2-full", "scope-clean-ec2f", "gen-clean-ec2f",
		"ec2_uses_profile_materialization", "k-ec2-full", "pending", plain("clean-ec2-full"), at(7), nil)
	scanCleanupPhase(t, ctx, db, "scope-clean-ec2f", "ec2_instance_node_materialization:scope-clean-ec2f", "gen-clean-ec2f", "cloud_resource_uid", t0)
	scanCleanupPhase(t, ctx, db, "scope-clean-ec2f", "aws_resource_materialization:scope-clean-ec2f", "gen-clean-ec2f", "cloud_resource_uid", t0)
	// Observability exemption: topology entity key and legacy reason are
	// claimable with no gate; an ordinary entity key is not.
	scanCleanupInsert(t, ctx, db, "clean-obs-topo", "scope-clean", "gen-clean",
		"observability_coverage_materialization", "k-obs-topo", "pending",
		`{"entity_key":"observability_topology:scope-clean","reason":"topology","source_system":"aws"}`, at(8), nil)
	scanCleanupInsert(t, ctx, db, "clean-obs-legacy", "scope-clean", "gen-clean",
		"observability_coverage_materialization", "k-obs-legacy", "pending",
		`{"entity_key":"clean-obs-legacy","reason":"observability source facts observed","source_system":"aws"}`, at(9), nil)
	ins("clean-obs-blocked", "gen-clean", "observability_coverage_materialization", "k-obs-blocked", 10)
	// Stale rows on the older generation: plain fenced, fan-out debt spared.
	ins("clean-stale-plain", "gen-clean-old", "deployment_mapping", "k-stale-plain", 11)
	scanCleanupInsert(t, ctx, db, "clean-stale-fanout-owed", "scope-clean", "gen-clean-old",
		"supply_chain_impact", "k-stale-owed", "pending",
		`{"entity_key":"clean-stale-fanout-owed","source_system":"aws","fanout_owed":true}`, at(12), nil)
	scanCleanupInsert(t, ctx, db, "clean-stale-fanout-rem", "scope-clean", "gen-clean-old",
		"supply_chain_impact", "k-stale-rem", "pending",
		`{"entity_key":"clean-stale-fanout-rem","source_system":"aws","fanout_remaining":["holder-a","holder-b"]}`, at(13), nil)
	scanCleanupInsert(t, ctx, db, "clean-stale-fanout-none", "scope-clean", "gen-clean-old",
		"supply_chain_impact", "k-stale-none", "pending",
		`{"entity_key":"clean-stale-fanout-none","source_system":"aws","fanout_remaining":[]}`, at(14), nil)
	scanCleanupInsert(t, ctx, db, "clean-stale-fanout-marker", "scope-clean", "gen-clean-old",
		"supply_chain_impact", "k-stale-marker", "pending",
		`{"entity_key":"clean-stale-fanout-marker","source_system":"aws","trigger":"manifest_dependency","fanout_owed":true}`, at(15), nil)
	scanCleanupInsert(t, ctx, db, "clean-stale-fanout-null", "scope-clean", "gen-clean-old",
		"supply_chain_impact", "k-stale-null", "pending",
		`{"entity_key":"clean-stale-fanout-null","source_system":"aws","fanout_remaining":null}`, at(16), nil)
	// Live fence: live holder fences its pending sibling; expired holder
	// reclaims itself and fences its sibling.
	ins("clean-fence-sibling", "gen-clean", "deployment_mapping", "k-fence", 16)
	scanCleanupInsert(t, ctx, db, "clean-fence-holder", "scope-clean", "gen-clean",
		"deployment_mapping", "k-fence", "claimed", plain("clean-fence-holder"), at(17), t0.Add(3*time.Hour))
	ins("clean-reclaim-sibling", "gen-clean", "deployment_mapping", "k-reclaim", 18)
	scanCleanupInsert(t, ctx, db, "clean-reclaim-holder", "scope-clean", "gen-clean",
		"deployment_mapping", "k-reclaim", "claimed", plain("clean-reclaim-holder"), at(19), t0.Add(time.Hour))
	// Search documents for the reserved arm.
	ins("clean-search-1", "gen-clean", "eshu_search_document", "k-search-1", 20)
	ins("clean-search-2", "gen-clean", "eshu_search_document", "k-search-2", 21)
	// NVD gate-waited generation: newest row boosted ahead of older plain work.
	seedGatePriorityWorkItem(t, ctx, db, "clean-nvd-boosted", "vuln-intel://nvd/_baseline/run-clean/2026/window",
		"gen-clean-nvd", at(90), "pending", nil)
	seedGatePriorityCheckpoint(t, ctx, db, "run-clean", 2026, false,
		"vuln-intel://nvd/_baseline/run-clean/2026/window", "gen-clean-nvd", t0)
	return t0.Add(2 * time.Hour)
}

// TestClaimBatchScanCleanupMatchesPreChangeLive is the bidirectional
// differential for the claim CTE scan cleanup: the shipped claim and the
// frozen pre-change claim hand out the identical ordered ids (EXCEPT 0/0
// both ways) on a fixture covering readiness, stale, fence, reserved-slot,
// and gate-boost shapes, at limits 1, 2, and unbounded.
func TestClaimBatchScanCleanupMatchesPreChangeLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the scan-cleanup differential")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedScanCleanupFixture(t, ctx, db)
	oldQuery := frozenPreScanCleanupClaim(t)

	cells := []struct {
		name   string
		limit  int
		filter []string
	}{
		{"unbounded", 1000, nil},
		{"limit-1-single-claim", 1, nil},
		{"limit-2-reserved", 2, nil},
		{"domain-filter", 1000, []string{"supply_chain_impact", "aws_relationship_materialization"}},
	}
	var full []string
	for _, cell := range cells {
		args := []any{now, cell.filter, "cleanup-diff", now.Add(time.Minute), cell.limit}
		newIDs := scanCleanupClaimIDs(ctx, t, db, ClaimReducerWorkBatchQuery, args)
		oldIDs := scanCleanupClaimIDs(ctx, t, db, oldQuery, args)
		if fmt.Sprint(newIDs) != fmt.Sprint(oldIDs) {
			t.Fatalf("%s: hand-out diverges (want EXCEPT 0/0 and same order):\nNEW = %v\nOLD = %v\nonly NEW = %v\nonly OLD = %v",
				cell.name, newIDs, oldIDs,
				staleGate11234Except(newIDs, oldIDs), staleGate11234Except(oldIDs, newIDs))
		}
		t.Logf("%s: %d claimed, identical both sides", cell.name, len(newIDs))
		if cell.name == "unbounded" {
			full = newIDs
		}
	}
	admitted := map[string]int{}
	for i, id := range full {
		admitted[id] = i
	}
	for _, want := range []string{
		"clean-plain-old", "clean-aws-ready", "clean-sg-full", "clean-ec2-full",
		"clean-obs-topo", "clean-obs-legacy", "clean-stale-fanout-owed",
		"clean-stale-fanout-rem", "clean-reclaim-holder", "clean-search-1", "clean-nvd-boosted",
	} {
		if _, ok := admitted[want]; !ok {
			t.Errorf("deciding row %s not admitted by the shipped claim: %v", want, full)
		}
	}
	for _, refused := range []string{
		"clean-aws-blocked", "clean-sg-partial", "clean-ec2-partial", "clean-obs-blocked",
		"clean-stale-plain", "clean-stale-fanout-none", "clean-stale-fanout-marker", "clean-stale-fanout-null",
		"clean-fence-sibling", "clean-fence-holder", "clean-reclaim-sibling",
	} {
		if _, ok := admitted[refused]; ok {
			t.Errorf("deciding row %s admitted, want refused: %v", refused, full)
		}
	}
	if admitted["clean-nvd-boosted"] > admitted["clean-plain-old"] {
		t.Errorf("gate-boosted row sorts after older plain work: %v", full)
	}
	// Funnel membership must match admission on the same fixture.
	var counts [5]int64
	if err := db.QueryRowContext(ctx, reducerClaimBatchFunnelQuery, now, nil, "cleanup-diff", now.Add(time.Minute)).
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

type scanCleanupPlanStats struct {
	rootHit   int64
	factHit   int64
	factScans int
	planning  float64
	execution float64
}

type scanCleanupPlanNode struct {
	NodeType        string                `json:"Node Type"`
	RelationName    string                `json:"Relation Name"`
	ActualLoops     int64                 `json:"Actual Loops"`
	SharedHitBlocks int64                 `json:"Shared Hit Blocks"`
	SharedReadBlock int64                 `json:"Shared Read Blocks"`
	Plans           []scanCleanupPlanNode `json:"Plans"`
}

type scanCleanupExplainDoc struct {
	Plan          scanCleanupPlanNode `json:"Plan"`
	PlanningTime  float64             `json:"Planning Time"`
	ExecutionTime float64             `json:"Execution Time"`
}

func (n *scanCleanupPlanNode) walkFactScans(stats *scanCleanupPlanStats) {
	if n.RelationName == "fact_work_items" && n.ActualLoops > 0 && strings.Contains(n.NodeType, "Scan") {
		stats.factScans++
		stats.factHit += n.SharedHitBlocks + n.SharedReadBlock
	}
	for i := range n.Plans {
		n.Plans[i].walkFactScans(stats)
	}
}

func scanCleanupExplain(ctx context.Context, t *testing.T, db *sql.DB, query, planCacheMode string, args []any) scanCleanupPlanStats {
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
	stats := scanCleanupPlanStats{
		rootHit:   docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlock,
		planning:  docs[0].PlanningTime,
		execution: docs[0].ExecutionTime,
	}
	docs[0].Plan.walkFactScans(&stats)
	return stats
}

// TestClaimBatchScanCleanupExplainLive measures the frozen pre-change claim
// against the shipped claim on the same 10,000-row backlog under both plan
// cache modes and requires strictly fewer root and fact_work_items buffer
// hits and executed fact_work_items scans after the cleanup. Buffer counts
// come from the JSON plan tree (root inclusive total; summed executed leaf
// scans on fact_work_items, which can never exceed the root total), so they
// are deterministic on this fixture; median warm execution time is logged
// as evidence and only a regression beyond 5% fails, because wall time on
// a shared runner is not deterministic.
func TestClaimBatchScanCleanupExplainLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the scan-cleanup EXPLAIN proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	t0 := time.Date(2026, time.November, 20, 0, 0, 0, 0, time.UTC)
	mustExecGateArgs(t, ctx, db, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'scope-exp-' || i, 'cloud', 'aws', 'scope-exp-' || i, NULL, 'aws', 'scope-exp-' || i,
       $1, $1, 'active', 'gen-exp-' || i, '{}'::jsonb FROM generate_series(1, 200) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
SELECT 'gen-exp-' || i, 'scope-exp-' || i, 'snapshot', 'fair', $1, $1, 'active', $1, NULL, '{}'::jsonb
FROM generate_series(1, 200) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at)
SELECT 'exp-' || i, 'scope-exp-' || (1 + (i % 200)), 'gen-exp-' || (1 + (i % 200)), 'reducer',
       CASE WHEN i % 2 = 0 THEN 'deployment_mapping' ELSE 'supply_chain_impact' END,
       'scope', 'exp-key-' || i, CASE WHEN i < 5000 THEN 'succeeded' ELSE 'pending' END, 0,
       jsonb_build_object('entity_key', 'exp-' || i, 'reason', 'cleanup', 'source_system', 'aws',
           'pad', repeat('x', 1500)),
       $1::timestamptz + make_interval(secs => i), $1::timestamptz + make_interval(secs => i)
FROM generate_series(0, 9999) AS i`, t0)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	oldQuery := frozenPreScanCleanupClaim(t)
	now := t0.Add(4 * time.Hour)
	args := []any{now, nil, "cleanup-explain", now.Add(time.Minute), 16}
	// Warm both sides once, then run five interleaved before/after pairs and
	// take the median execution time of each side: interleaving cancels
	// shared-host CPU bursts that otherwise skew back-to-back loops, while
	// buffers and scan counts are taken from the final run where they are
	// deterministic.
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		scanCleanupExplain(ctx, t, db, oldQuery, mode, args)
		scanCleanupExplain(ctx, t, db, ClaimReducerWorkBatchQuery, mode, args)
		var before, after scanCleanupPlanStats
		beforeExecs := make([]float64, 0, 5)
		afterExecs := make([]float64, 0, 5)
		for range 5 {
			before = scanCleanupExplain(ctx, t, db, oldQuery, mode, args)
			beforeExecs = append(beforeExecs, before.execution)
			after = scanCleanupExplain(ctx, t, db, ClaimReducerWorkBatchQuery, mode, args)
			afterExecs = append(afterExecs, after.execution)
		}
		slices.Sort(beforeExecs)
		slices.Sort(afterExecs)
		beforeMs := beforeExecs[len(beforeExecs)/2]
		afterMs := afterExecs[len(afterExecs)/2]
		t.Logf("%s BEFORE root_shared_hit=%d fact_shared_hit=%d fact_scans=%d planning_ms=%.3f execution_ms=%.3f",
			mode, before.rootHit, before.factHit, before.factScans, before.planning, beforeMs)
		t.Logf("%s AFTER  root_shared_hit=%d fact_shared_hit=%d fact_scans=%d planning_ms=%.3f execution_ms=%.3f",
			mode, after.rootHit, after.factHit, after.factScans, after.planning, afterMs)
		if after.factHit > after.rootHit || before.factHit > before.rootHit {
			t.Errorf("%s: leaf fact hits exceed root total (before %d>%d, after %d>%d); parser is double counting",
				mode, before.factHit, before.rootHit, after.factHit, after.rootHit)
		}
		if after.rootHit >= before.rootHit {
			t.Errorf("%s: root shared hits after = %d, want fewer than before = %d", mode, after.rootHit, before.rootHit)
		}
		if after.factScans >= before.factScans {
			t.Errorf("%s: fact_work_items scans after = %d, want fewer than before = %d",
				mode, after.factScans, before.factScans)
		}
		if after.factHit >= before.factHit {
			t.Errorf("%s: fact_work_items shared hits after = %d, want fewer than before = %d", mode, after.factHit, before.factHit)
		}
		if afterMs > beforeMs*1.05 {
			t.Errorf("%s: median execution after = %.3f ms regresses more than 5%% vs before = %.3f ms", mode, afterMs, beforeMs)
		}
	}
}
