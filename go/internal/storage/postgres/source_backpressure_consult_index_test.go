// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestFactWorkItemsReducerClaimableSourceIndexMigration pins migration 378
// (#11512): a single isolated CREATE INDEX CONCURRENTLY IF NOT EXISTS
// statement targeting stage='reducer' AND status IN ('pending','retrying') so
// bootstrap runs it in autocommit without blocking queue writers (#7004).
func TestFactWorkItemsReducerClaimableSourceIndexMigration(t *testing.T) {
	t.Parallel()

	const name = "fact_work_items_reducer_claimable_source_idx"
	migration := MigrationSQL(name)
	normalized := strings.Join(strings.Fields(migration), " ")
	for _, fragment := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name,
		"ON fact_work_items ( COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown'), visible_at, work_item_id )",
		"WHERE stage = 'reducer' AND status IN ('pending', 'retrying')",
	} {
		if !strings.Contains(normalized, strings.Join(strings.Fields(fragment), " ")) {
			t.Fatalf("migration %q missing %q", name, fragment)
		}
	}
	_, statement, found := strings.Cut(migration, "CREATE INDEX")
	if !found {
		t.Fatalf("migration %q has no CREATE INDEX statement", name)
	}
	if terminators := strings.Count(statement, ";"); terminators != 1 {
		t.Fatalf("concurrent index migration %q has %d SQL statements, want 1", name, terminators)
	}
	if !coordination.IsSoleConcurrentIndexStatement(migration) {
		t.Fatalf("migration %q is not one isolated concurrent-index statement", name)
	}
}

// legacySourceClaimableSignalQuery is the pre-#11512 activeFactWorkItemsPerRowCTE
// reference query used solely as the EXCEPT ALL row-set oracle in live tests.
func legacySourceClaimableSignalQuery(bounded bool) string {
	selectHead := boundedSourceSignalSelectHead + "\n"
	tail := boundedSourceSignalGroupTail + "\n"
	if bounded {
		selectHead = "SELECT\n"
		tail = "  AND " + sourceClaimablePayloadSourceExpr + " IN ($4, 'unknown')\n" +
			"  AND " + sourceClaimableAttributedSourceExpr + " = $4\n"
	}
	return "WITH " + activeFactWorkItemsPerRowCTE + ",\n" +
		reducerClaimReadinessRequirementsCTE() + "\n" +
		selectHead +
		sourceClaimableAggregateColumnsSQL + "\n" +
		"FROM active_fact_work_items AS work\n" +
		"JOIN ingestion_scopes AS scope\n" +
		"  ON scope.scope_id = work.scope_id\n" +
		parkedWaitProbeSQL +
		"WHERE work.stage = 'reducer'\n" +
		"  AND work.status IN ('pending', 'retrying')\n" +
		"  AND (work.visible_at IS NULL OR work.visible_at <= $1)\n" +
		tail
}

// TestSourceBackpressureConsultUsesClaimableSourceIndexAndMatchesLegacy proves
// #11512 on live PostgreSQL against bloated succeeded history:
//   - both grouped and bounded signal queries pick
//     fact_work_items_reducer_claimable_source_idx (never Seq Scan,
//     fact_work_items_scope_generation_idx,
//     fact_work_items_reducer_source_claim_idx, or
//     fact_work_items_stage_domain_status_idx) under unprepared exec,
//     force_generic_plan, and an un-analyzed freshly built index;
//   - EXCEPT ALL in both directions returns 0 diffs against the pre-#11512
//     reference query across pending, retrying, parked waits, future
//     visible_at, blank payload fallback, unknown sources, readiness-gated
//     domains, superseded/newer-pending/null-active generations, and absent
//     sources;
//   - Go store grouped and bounded signals match for every source.
func TestSourceBackpressureConsultUsesClaimableSourceIndexAndMatchesLegacy(t *testing.T) {
	dsn := reducerClaimBenchmarkDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11512 consult index plan and parity proof")
	}
	ctx := context.Background()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = database.Close() }()
	sqlConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated postgres connection: %v", err)
	}
	defer func() { _ = sqlConn.Close() }()
	conn := reducerClaimBenchmarkConn{conn: sqlConn}

	schemaName := fmt.Sprintf("source_bp_11512_%d", time.Now().UnixNano())
	defer func() { _, _ = conn.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE") }()
	if err := createReducerClaimBenchmarkSchema(ctx, conn, schemaName); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}

	now := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	seedConsultIndexFixture(t, ctx, conn, now)
	if _, err := conn.ExecContext(ctx, "VACUUM ANALYZE ingestion_scopes, scope_generations, fact_work_items, reducer_waiting_items, graph_projection_phase_state"); err != nil {
		t.Fatalf("vacuum analyze fixture: %v", err)
	}

	cfg := sourceBackpressureTestConfig()
	engageCutoff := now.Add(-cfg.EngageAge)
	releaseCutoff := now.Add(-cfg.ReleaseAge)
	sources := []string{"vulnerability_intelligence", "git", "aws", "reducer", "unknown"}

	// 1. Live EXPLAIN plan assertions under unprepared QueryExecModeExec.
	assertConsultIndexPlan(t, "grouped (unprepared)", explainOne(t, ctx, sqlConn, sourceClaimableSignalQuery, now, engageCutoff, releaseCutoff))
	for _, src := range sources {
		plan := explainOne(t, ctx, sqlConn, boundedSourceSignalQuery(), now, engageCutoff, releaseCutoff, src)
		assertConsultIndexPlan(t, "bounded:"+src+" (unprepared)", plan)
		if src == "git" || src == "reducer" || src == "unknown" {
			assertScopeGenerationsNeverExecuted(t, "bounded:"+src+" (unprepared)", plan)
		}
	}

	// 2. Live EXPLAIN plan assertions under SET LOCAL plan_cache_mode = force_generic_plan.
	assertConsultIndexPlan(t, "grouped (force_generic_plan)", explainForceGeneric(t, ctx, sqlConn, sourceClaimableSignalQuery, now, engageCutoff, releaseCutoff))
	for _, src := range sources {
		plan := explainForceGeneric(t, ctx, sqlConn, boundedSourceSignalQuery(), now, engageCutoff, releaseCutoff, src)
		assertConsultIndexPlan(t, "bounded:"+src+" (force_generic_plan)", plan)
		if src == "git" || src == "reducer" || src == "unknown" {
			assertScopeGenerationsNeverExecuted(t, "bounded:"+src+" (force_generic_plan)", plan)
		}
	}

	// 3. EXCEPT ALL row-set equivalence (both directions = 0 diffs) vs legacy query.
	assertExceptAllZero(t, ctx, sqlConn, "grouped", legacySourceClaimableSignalQuery(false), sourceClaimableSignalQuery, now, engageCutoff, releaseCutoff)
	for _, src := range append(append([]string(nil), sources...), "nonexistent-source") {
		assertExceptAllZero(t, ctx, sqlConn, "bounded:"+src, legacySourceClaimableSignalQuery(true), boundedSourceSignalQuery(), now, engageCutoff, releaseCutoff, src)
	}

	// 4. Go store parity: grouped vs bounded signals match identically, and the
	// explicit literal payload source_system='unknown' row on sc-1 stays under
	// 'unknown' (6h oldest age) instead of falling back to sc-1's scope source.
	store := NewWorkflowControlStore(conn)
	grouped, err := store.sourceClaimableSignals(ctx, cfg, now)
	if err != nil {
		t.Fatalf("sourceClaimableSignals: %v", err)
	}
	bySource := make(map[string]workflow.SourceQueueSignal, len(grouped))
	for _, sig := range grouped {
		bySource[sig.SourceSystem] = sig
	}
	if got := bySource["unknown"].OldestClaimableAge; got != 6*time.Hour {
		t.Fatalf("unknown oldest claimable age = %s, want 6h from explicit payload='unknown' row on sc-1", got)
	}
	for _, src := range append(append([]string(nil), sources...), "nonexistent-source") {
		bounded, err := store.sourceClaimableSignalForSource(ctx, cfg, src, now)
		if err != nil {
			t.Fatalf("sourceClaimableSignalForSource(%s): %v", src, err)
		}
		want := bySource[src]
		want.SourceSystem = src
		if bounded != want {
			t.Fatalf("store parity mismatch for %s: bounded=%+v grouped=%+v", src, bounded, want)
		}
	}

	// 5. Un-analyzed newly built index still drives both grouped and bounded consults.
	if _, err := conn.ExecContext(ctx, "DROP INDEX fact_work_items_reducer_claimable_source_idx"); err != nil {
		t.Fatalf("drop index for un-analyzed check: %v", err)
	}
	if _, err := conn.ExecContext(ctx, MigrationSQL("fact_work_items_reducer_claimable_source_idx")); err != nil {
		t.Fatalf("recreate index concurrently: %v", err)
	}
	assertConsultIndexPlan(t, "grouped (un-analyzed)", explainOne(t, ctx, sqlConn, sourceClaimableSignalQuery, now, engageCutoff, releaseCutoff))
	assertConsultIndexPlan(t, "bounded:vulnerability_intelligence (un-analyzed)", explainOne(t, ctx, sqlConn, boundedSourceSignalQuery(), now, engageCutoff, releaseCutoff, "vulnerability_intelligence"))

	// 6. When all candidate work rows are on active generations, the guarded
	// gen_check lateral never probes scope_generations on either grouped or bounded.
	if _, err := conn.ExecContext(ctx, "DELETE FROM fact_work_items WHERE work_item_id LIKE 'edge-%'"); err != nil {
		t.Fatalf("delete edge-generation rows: %v", err)
	}
	groupedActiveOnly := explainOne(t, ctx, sqlConn, sourceClaimableSignalQuery, now, engageCutoff, releaseCutoff)
	assertConsultIndexPlan(t, "grouped (active-only)", groupedActiveOnly)
	assertScopeGenerationsNeverExecuted(t, "grouped (active-only)", groupedActiveOnly)
	vulnActiveOnly := explainOne(t, ctx, sqlConn, boundedSourceSignalQuery(), now, engageCutoff, releaseCutoff, "vulnerability_intelligence")
	assertConsultIndexPlan(t, "bounded:vulnerability_intelligence (active-only)", vulnActiveOnly)
	assertScopeGenerationsNeverExecuted(t, "bounded:vulnerability_intelligence (active-only)", vulnActiveOnly)
}

func assertConsultIndexPlan(t *testing.T, label, plan string) {
	t.Helper()
	const wantIdx = "fact_work_items_reducer_claimable_source_idx"
	if !strings.Contains(plan, wantIdx) {
		t.Fatalf("%s: plan did not use %s:\n%s", label, wantIdx, plan)
	}
	for _, banned := range []string{
		"fact_work_items_scope_generation_idx",
		"fact_work_items_reducer_source_claim_idx",
		"fact_work_items_stage_domain_status_idx",
		"fact_work_items_status_idx",
		"Seq Scan on fact_work_items",
	} {
		if strings.Contains(plan, banned) {
			t.Fatalf("%s: plan used banned scan %q:\n%s", label, banned, plan)
		}
	}
	assertCandidateScopesUsesPkeyAny(t, label, plan)
}

func assertCandidateScopesUsesPkeyAny(t *testing.T, label, plan string) {
	t.Helper()
	_, after, found := strings.Cut(plan, "CTE candidate_scopes")
	if !found {
		t.Fatalf("%s: plan missing CTE candidate_scopes:\n%s", label, plan)
	}
	section := after
	if next, _, hasNext := strings.Cut(after, "CTE active_work_scopes"); hasNext {
		section = next
	}
	if !strings.Contains(section, "ingestion_scopes_pkey") || !strings.Contains(section, "= ANY") {
		t.Fatalf("%s: CTE candidate_scopes did not use ingestion_scopes_pkey with = ANY:\n%s", label, section)
	}
}

func assertScopeGenerationsNeverExecuted(t *testing.T, label, plan string) {
	t.Helper()
	lines := strings.Split(plan, "\n")
	sawScopeGenerations := false
	for i, line := range lines {
		if !strings.Contains(line, "scope_generations") {
			continue
		}
		sawScopeGenerations = true
		if strings.Contains(line, "never executed") {
			continue
		}
		// PG18 also reports Index Searches: 0 on the line following an unexecuted index scan.
		if i+1 < len(lines) && strings.Contains(lines[i+1], "Index Searches: 0") {
			continue
		}
		t.Fatalf("%s: scope_generations node executed despite all candidate rows being on active generations:\nline: %s\nplan:\n%s", label, line, plan)
	}
	if !sawScopeGenerations {
		t.Fatalf("%s: plan never mentions scope_generations (gen_check lateral missing):\n%s", label, plan)
	}
}

func explainForceGeneric(t *testing.T, ctx context.Context, sqlConn *sql.Conn, query string, now, engage, release time.Time, source ...string) string {
	t.Helper()
	tx, err := sqlConn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin force_generic tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("set force_generic_plan: %v", err)
	}
	types := "timestamptz, timestamptz, timestamptz"
	args := fmt.Sprintf("'%s'::timestamptz, '%s'::timestamptz, '%s'::timestamptz",
		now.UTC().Format(time.RFC3339), engage.UTC().Format(time.RFC3339), release.UTC().Format(time.RFC3339))
	if len(source) == 1 {
		types += ", text"
		args += fmt.Sprintf(", '%s'::text", strings.ReplaceAll(source[0], "'", "''"))
	}
	if _, err := tx.ExecContext(ctx, "PREPARE consult_11512 ("+types+") AS "+query); err != nil {
		t.Fatalf("prepare force_generic: %v", err)
	}
	defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE consult_11512") }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, COSTS OFF, BUFFERS OFF, TIMING OFF) EXECUTE consult_11512("+args+")")
	if err != nil {
		t.Fatalf("explain force_generic: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan force_generic explain: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("force_generic explain rows: %v", err)
	}
	_ = rows.Close()
	return strings.Join(lines, "\n")
}

func assertExceptAllZero(t *testing.T, ctx context.Context, sqlConn *sql.Conn, label, leftQuery, rightQuery string, args ...any) {
	t.Helper()
	diffSQL := "SELECT COUNT(*) FROM ((\n" + leftQuery + "\n) EXCEPT ALL (\n" + rightQuery + "\n)) AS d"
	var leftMinusRight, rightMinusLeft int64
	if err := sqlConn.QueryRowContext(ctx, diffSQL, unpreparedSignalArgs(args...)...).Scan(&leftMinusRight); err != nil {
		t.Fatalf("%s EXCEPT ALL (left-right): %v", label, err)
	}
	revSQL := "SELECT COUNT(*) FROM ((\n" + rightQuery + "\n) EXCEPT ALL (\n" + leftQuery + "\n)) AS d"
	if err := sqlConn.QueryRowContext(ctx, revSQL, unpreparedSignalArgs(args...)...).Scan(&rightMinusLeft); err != nil {
		t.Fatalf("%s EXCEPT ALL (right-left): %v", label, err)
	}
	if leftMinusRight != 0 || rightMinusLeft != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: left-right=%d right-left=%d, want 0/0", label, leftMinusRight, rightMinusLeft)
	}
}

func seedConsultIndexFixture(t *testing.T, ctx context.Context, conn reducerClaimBenchmarkConn, now time.Time) {
	t.Helper()
	// 600 scopes across vulnerability_intelligence, git, reducer, aws, blank, plus null active_generation_id cases.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, parent_scope_id,
  collector_kind, partition_key, status, active_generation_id, payload,
  observed_at, ingested_at
)
SELECT
  'sc-' || i, 'repository',
  CASE
    WHEN i <= 200 THEN 'vulnerability_intelligence'
    WHEN i <= 420 THEN 'git'
    WHEN i <= 520 THEN 'reducer'
    WHEN i <= 580 THEN 'aws'
    ELSE ''
  END,
  'key-' || i, NULL, 'git', 'p-' || (i % 16), 'active',
  CASE WHEN i BETWEEN 561 AND 570 THEN NULL ELSE 'gen-act-' || i END,
  '{}'::jsonb, $1, $1
FROM generate_series(1, 600) AS i`, now); err != nil {
		t.Fatalf("seed scopes: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status, activated_at, payload)
SELECT 'gen-act-' || i, 'sc-' || i, 'snapshot', 'act', $1, $1, 'active', $1, '{}'::jsonb
FROM generate_series(1, 600) AS i WHERE i NOT BETWEEN 561 AND 570`, now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("seed active generations: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status, activated_at, superseded_at, payload)
SELECT 'gen-old-' || i, 'sc-' || i, 'snapshot', 'old', $1, $1, 'superseded', $1, $2, '{}'::jsonb
FROM generate_series(1, 600) AS i WHERE i <= 40 OR i BETWEEN 561 AND 565`, now.Add(-24*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("seed superseded generations: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status, payload)
SELECT 'gen-pend-' || i, 'sc-' || i, 'snapshot', 'pend', $1, $1, 'pending', '{}'::jsonb
FROM generate_series(1, 600) AS i WHERE i BETWEEN 41 AND 50 OR i BETWEEN 566 AND 570`, now.Add(-30*time.Minute)); err != nil {
		t.Fatalf("seed pending generations: %v", err)
	}
	// 50,000 historical succeeded reducer rows bloating fact_work_items_reducer_source_claim_idx.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_work_items (
  work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
  status, attempt_count, payload, created_at, updated_at
)
SELECT
  'hist-' || g, 'sc-' || (1 + (g % 560)), 'gen-act-' || (1 + (g % 560)),
  'reducer',
  (ARRAY['supply_chain_impact','workload_materialization','code_call_materialization','aws_relationship_materialization'])[1 + (g % 4)],
  'scope', 'succeeded', 1,
  CASE
    WHEN g % 10 = 0 THEN jsonb_build_object('entity_key', 'h-' || g, 'source_system', '')
    WHEN (1 + (g % 560)) <= 200 THEN jsonb_build_object('entity_key', 'h-' || g, 'source_system', 'vulnerability_intelligence')
    WHEN (1 + (g % 560)) <= 420 THEN jsonb_build_object('entity_key', 'h-' || g, 'source_system', 'git')
    WHEN (1 + (g % 560)) <= 520 THEN jsonb_build_object('entity_key', 'h-' || g, 'source_system', 'reducer')
    ELSE jsonb_build_object('entity_key', 'h-' || g, 'source_system', 'aws')
  END,
  $1::timestamptz - ((g % 500) * interval '1 minute'), $1::timestamptz
FROM generate_series(1, 50000) AS g`, now); err != nil {
		t.Fatalf("seed historical succeeded rows: %v", err)
	}
	// Active pending + retrying rows across all sources, blank payload fallback, future visible_at, readiness-gated, and unknown.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_work_items (
  work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
  status, attempt_count, visible_at, payload, created_at, updated_at, reopened_at
)
SELECT
  'act-' || g,
  'sc-' || sid,
  'gen-act-' || sid,
  'reducer',
  CASE WHEN g % 12 = 0 THEN 'aws_relationship_materialization' ELSE 'supply_chain_impact' END,
  'scope',
  CASE WHEN g % 4 = 0 THEN 'retrying' ELSE 'pending' END,
  CASE WHEN g % 4 = 0 THEN 1 ELSE 0 END,
  CASE
    WHEN g % 17 = 0 THEN $1::timestamptz + interval '30 minutes'
    WHEN g % 4 = 0 THEN $1::timestamptz - interval '5 minutes'
    ELSE NULL
  END,
  CASE
    WHEN sid > 580 THEN jsonb_build_object('entity_key', 'e-' || g, 'source_system', '')
    WHEN g % 7 = 0 THEN jsonb_build_object('entity_key', 'e-' || g, 'source_system', '  ')
    WHEN sid <= 200 THEN jsonb_build_object('entity_key', 'e-' || g, 'source_system', 'vulnerability_intelligence')
    WHEN sid <= 420 THEN jsonb_build_object('entity_key', 'e-' || g, 'source_system', 'git')
    WHEN sid <= 520 THEN jsonb_build_object('entity_key', 'e-' || g, 'source_system', 'reducer')
    ELSE jsonb_build_object('entity_key', 'e-' || g, 'source_system', 'aws')
  END,
  $1::timestamptz - ((g % 240) * interval '1 minute'),
  $1::timestamptz,
  CASE WHEN g % 10 = 0 THEN $1::timestamptz - interval '20 minutes' ELSE NULL END
FROM generate_series(1, 1500) AS g
CROSS JOIN LATERAL (
  SELECT CASE
    WHEN g <= 600 THEN 1 + (g % 200)
    WHEN g <= 1200 THEN 201 + (g % 220)
    WHEN g <= 1400 THEN 421 + (g % 100)
    WHEN g <= 1470 THEN 521 + (g % 40)
    ELSE 581 + (g % 20)
  END AS sid
) AS s`, now); err != nil {
		t.Fatalf("seed active rows: %v", err)
	}
	// Explicit literal payload source_system='unknown' under a 'vulnerability_intelligence'
	// scope: must attribute to 'unknown' (never falling back to scope.source_system).
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_work_items (
  work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
  status, attempt_count, payload, created_at, updated_at
)
VALUES (
  'act-explicit-unknown-vuln', 'sc-1', 'gen-act-1', 'reducer',
  'supply_chain_impact', 'scope', 'pending', 0,
  jsonb_build_object('entity_key', 'explicit-unknown-vuln', 'source_system', 'unknown'),
  $1::timestamptz - interval '6 hours', $1::timestamptz
)`, now); err != nil {
		t.Fatalf("seed explicit unknown payload row: %v", err)
	}
	// Edge generations: superseded older (excluded), newer pending (included), null-active superseded (excluded), null-active pending (included).
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, status, attempt_count, payload, created_at, updated_at)
SELECT 'edge-old-' || i, 'sc-' || i, 'gen-old-' || i, 'reducer', 'supply_chain_impact', 'scope', 'pending', 0,
  jsonb_build_object('entity_key', 'eo-' || i, 'source_system', 'vulnerability_intelligence'), $1::timestamptz - interval '5 hours', $1::timestamptz
FROM generate_series(1, 20) AS i
UNION ALL
SELECT 'edge-np-' || i, 'sc-' || i, 'gen-pend-' || i, 'reducer', 'supply_chain_impact', 'scope', 'pending', 0,
  jsonb_build_object('entity_key', 'enp-' || i, 'source_system', 'vulnerability_intelligence'), $1::timestamptz - interval '25 minutes', $1::timestamptz
FROM generate_series(41, 50) AS i
UNION ALL
SELECT 'edge-null-sup-' || i, 'sc-' || i, 'gen-old-' || i, 'reducer', 'supply_chain_impact', 'scope', 'pending', 0,
  jsonb_build_object('entity_key', 'ens-' || i, 'source_system', 'aws'), $1::timestamptz - interval '5 hours', $1::timestamptz
FROM generate_series(561, 565) AS i
UNION ALL
SELECT 'edge-null-pend-' || i, 'sc-' || i, 'gen-pend-' || i, 'reducer', 'supply_chain_impact', 'scope', 'pending', 0,
  jsonb_build_object('entity_key', 'enp2-' || i, 'source_system', 'aws'), $1::timestamptz - interval '25 minutes', $1::timestamptz
FROM generate_series(566, 570) AS i`, now); err != nil {
		t.Fatalf("seed edge-generation rows: %v", err)
	}
	// Commit phase state for half of readiness-gated rows so both ready and non-ready paths are exercised.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at)
SELECT scope_id, payload->>'entity_key', generation_id, generation_id, 'cloud_resource_uid', 'canonical_nodes_committed', $1, $1
FROM fact_work_items
WHERE work_item_id LIKE 'act-%' AND domain = 'aws_relationship_materialization' AND (substring(work_item_id from 5)::int % 24 = 0)
ON CONFLICT DO NOTHING`, now); err != nil {
		t.Fatalf("seed phase state: %v", err)
	}
	// Park a subset of retrying rows in reducer_waiting_items plus ghost wait rows.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO reducer_waiting_items (work_item_id, waits_for_kind, waits_for_key, scope_id, generation_id, domain, failure_class, first_deferred_at, updated_at)
SELECT work_item_id, 'phase_committed', jsonb_build_object('k', work_item_id), scope_id, generation_id, domain, 'readiness_wait', $1, $1
FROM fact_work_items
WHERE work_item_id LIKE 'act-%' AND status = 'retrying' AND right(work_item_id, 1) IN ('0', '4')`, now); err != nil {
		t.Fatalf("seed parked waits: %v", err)
	}
}
