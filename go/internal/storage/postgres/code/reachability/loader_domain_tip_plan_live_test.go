// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
)

// domainTipRuns is the multi-repo fixture width. #7929's proof seeded one
// repository, so scope_id, acceptance_unit_id, source_run_id, and
// generation_id each had n_distinct = 1 and the planner's independent
// selectivity product never collapsed. Hundreds of distinct runs (QA environment:
// 430 scopes, 895 runs, 1,259 generations, 8 domains) is what drives the
// pre-#12926 estimate to rows=1 per run.
const domainTipRuns = 480

// seedDomainTipCorpus seeds domainTipRuns complete full runs under one
// prefix: each with an active generation, a superseded generation, both
// reducer work items succeeded, 20 to 1,200 completed intents spread over
// eight projection domains (code_calls and inheritance_edges among them),
// and a current watermark except every 40th run. It VACUUM ANALYZEs the
// intents so migration 522's statistics object is populated.
func seedDomainTipCorpus(t *testing.T, ctx context.Context, db *sql.DB, prefix string) {
	t.Helper()
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		like := prefix + "%"
		for _, q := range []string{
			`DELETE FROM code_reachability_repository_watermarks WHERE scope_id LIKE $1`,
			`DELETE FROM shared_projection_intents WHERE scope_id LIKE $1`,
			`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE $1`,
			`DELETE FROM fact_work_items WHERE scope_id LIKE $1`,
			`DELETE FROM scope_generations WHERE scope_id LIKE $1`,
			`DELETE FROM ingestion_scopes WHERE scope_id LIKE $1`,
		} {
			if _, err := db.ExecContext(cctx, q, like); err != nil {
				t.Logf("cleanup %q: %v", q, err)
			}
		}
	})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin corpus seed: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Synchronous commit so the VACUUM below can set hint bits and mark the
	// pages all-visible (see seedCompletedIntentsRun).
	stmts := []string{
		`SET LOCAL synchronous_commit = on`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		   observed_at, ingested_at, status, active_generation_id, payload)
		 SELECT $1 || 'scope-' || i, 'repository', 'git', $1 || 'scope-' || i, 'git', $1 || 'scope-' || i,
		   now() - interval '3 days', now() - interval '3 days', 'active', $1 || 'gen-' || i || '-a', '{}'::jsonb
		 FROM generate_series(1, $2::int) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, is_delta)
		 SELECT $1 || 'gen-' || i || '-' || k, $1 || 'scope-' || i, 'manual', now() - interval '3 days', now() - interval '3 days',
		   CASE WHEN k = 'a' THEN 'active' ELSE 'superseded' END, now() - interval '3 days', false
		 FROM generate_series(1, $2::int) AS i CROSS JOIN (VALUES ('a'), ('o')) AS g(k)`,
		`INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
		 SELECT $1 || 'scope-' || i, $1 || 'repo-' || i, $1 || 'run-' || i || '-' || k, $1 || 'gen-' || i || '-' || k,
		   now() - interval '3 days', now() - interval '3 days'
		 FROM generate_series(1, $2::int) AS i CROSS JOIN (VALUES ('a'), ('o')) AS g(k)`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
		 SELECT $1 || 'wi-' || i || '-' || k || '-' || d, $1 || 'scope-' || i, $1 || 'gen-' || i || '-' || k, 'reducer', d, 'succeeded', 1,
		   '{}'::jsonb, now() - interval '3 days', now() - interval '3 days'
		 FROM generate_series(1, $2::int) AS i CROSS JOIN (VALUES ('a'), ('o')) AS g(k)
		 CROSS JOIN (VALUES ('code_call_materialization'), ('inheritance_materialization')) AS w(d)`,
		`INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id,
		   source_run_id, generation_id, payload, created_at, completed_at)
		 SELECT $1 || 'intent-' || r.i || '-' || gen.k || '-' || g,
		   (ARRAY['code_calls', 'code_calls', 'code_calls', 'code_calls', 'inheritance_edges', 'repo_dependency',
		          'workload_dependency', 'platform_infra', 'sql_relationships', 'code_imports'])[1 + g % 10],
		   'part-' || (g % 64), $1 || 'scope-' || r.i, $1 || 'repo-' || r.i, $1 || 'repo-' || r.i,
		   $1 || 'run-' || r.i || '-' || gen.k, $1 || 'gen-' || r.i || '-' || gen.k, '{}'::jsonb,
		   now() - interval '2 days' + (g || ' seconds')::interval,
		   now() - interval '1 day' + (((r.i * 13 + g) % 40000) || ' seconds')::interval
		 FROM (SELECT i, 20 + (i * 7919) % 1181 AS n FROM generate_series(1, $2::int) AS i) AS r
		 CROSS JOIN (VALUES ('a', 1.0), ('o', 0.5)) AS gen(k, frac)
		 CROSS JOIN LATERAL generate_series(1, (r.n * gen.frac)::int) AS g`,
		`INSERT INTO code_reachability_repository_watermarks (scope_id, generation_id, repository_id, truncated, updated_at, verdict_schema_epoch)
		 SELECT $1 || 'scope-' || i, $1 || 'gen-' || i || '-a', $1 || 'repo-' || i, false, now(), $3::int
		 FROM generate_series(1, $2::int) AS i WHERE i % 40 <> 0`,
	}
	for i, q := range stmts {
		var args []any
		switch {
		case i == 0:
		case i == len(stmts)-1:
			args = []any{prefix, domainTipRuns, reachabilitystore.CodeReachabilityVerdictSchemaEpoch}
		default:
			args = []any{prefix, domainTipRuns}
		}
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed domain-tip corpus statement %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit domain-tip corpus: %v", err)
	}
	for _, q := range []string{
		`VACUUM ANALYZE shared_projection_intents`,
		`ANALYZE ingestion_scopes`, `ANALYZE scope_generations`, `ANALYZE shared_projection_acceptance`,
		`ANALYZE fact_work_items`, `ANALYZE code_reachability_repository_watermarks`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestCodeReachabilityDomainTipPlanAtMultiRepoScale is the #12926 live plan
// proof. On a multi-repo corpus the shipped candidate statement must read
// each traversed domain's newest completed_at with exactly one backward
// index-only LIMIT-1 probe on shared_projection_intents_acceptance_completed_idx
// per ready run: two probe nodes, each looped once per ready run, each
// returning at most one row per loop, priced above rows=1 (migration 522's
// statistics), and never the acceptance_lookup_idx heap walk.
//
// The pre-#12926 IN-list probe fails this proof even on an all-visible heap:
// it walks every completed code-edge intent of the run forward (hundreds of
// rows per loop), and at the QA environment's ~94% all-visible it flips to
// acceptance_lookup_idx, which is the 867 GB DataFileRead the issue measured.
func TestCodeReachabilityDomainTipPlanAtMultiRepoScale(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	epoch := reachabilitystore.CodeReachabilityVerdictSchemaEpoch
	prefix := fmt.Sprintf("tip12926-%d-", time.Now().UnixNano())

	var kinds string
	if err := db.QueryRowContext(ctx, `SELECT stxkind::text FROM pg_statistic_ext WHERE stxname = $1`, domainTipStatsName).Scan(&kinds); err != nil {
		t.Fatalf("statistics object %s missing (migration 522): %v", domainTipStatsName, err)
	}
	if kinds != "{f}" {
		t.Fatalf("statistics object %s kinds = %s, want {f} (dependencies only)", domainTipStatsName, kinds)
	}
	seedDomainTipCorpus(t, ctx, db, prefix)

	nodes, ms := explainCandidate(t, ctx, db, reachabilitystore.ListPendingCodeReachabilityInputsSQL, epoch)
	probes := latestProbeNodes(nodes)
	var probeBlocks float64
	for _, n := range nodes {
		if n.IndexName == "shared_projection_intents_acceptance_lookup_idx" {
			t.Fatalf("candidate plan reads shared_projection_intents_acceptance_lookup_idx (%s on %s), want only the completed index", n.NodeType, n.Alias)
		}
	}
	if len(probes) != 2 {
		t.Fatalf("candidate plan has %d latest-probe scans, want exactly 2 (one per traversed domain, no duplicated subplans): %+v", len(probes), probes)
	}
	for _, p := range probes {
		probeBlocks += p.SharedHit + p.SharedRead
		if p.NodeType != "Index Only Scan" || p.ScanDirection != "Backward" || p.IndexName != completedIntentsIndexName {
			t.Fatalf("latest probe %s is %s %s using %q, want Index Only Scan Backward using %s", p.Alias, p.NodeType, p.ScanDirection, p.IndexName, completedIntentsIndexName)
		}
		if p.ActualLoops < domainTipRuns {
			t.Fatalf("latest probe %s looped %.0f times, want once per ready run (>= %d)", p.Alias, p.ActualLoops, domainTipRuns)
		}
		if p.ActualRows > 1 {
			t.Fatalf("latest probe %s returned %.2f rows per loop, want at most 1 (a LIMIT-1 index tip)", p.Alias, p.ActualRows)
		}
		if p.PlanRows <= 1 {
			t.Fatalf("latest probe %s estimated %.0f rows per run, want > 1: the run-key selectivity collapsed (migration 522 statistics missing or not analyzed)", p.Alias, p.PlanRows)
		}
	}

	preNodes, preMs := explainCandidate(t, ctx, db, preTipCandidateSQL(t), epoch)
	var preBlocks, preRowsPerLoop float64
	for _, p := range latestProbeNodes(preNodes) {
		preBlocks += p.SharedHit + p.SharedRead
		preRowsPerLoop += p.ActualRows
	}
	t.Logf("#12926 latest probe at %d runs: per-domain tip %.0f blocks, %.2f ms total; pre-#12926 IN-list %.0f blocks, %.2f rows/loop, %.2f ms total",
		domainTipRuns, probeBlocks, ms, preBlocks, preRowsPerLoop, preMs)
	if probeBlocks >= preBlocks {
		t.Fatalf("per-domain tip read %.0f probe blocks, pre-#12926 IN-list read %.0f: want strictly fewer", probeBlocks, preBlocks)
	}
}
