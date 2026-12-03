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

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	readinessGatedBenchScopeCount    = 256
	readinessGatedBenchUnitsPerScope = 16
	readinessGatedBenchBatchLimit    = 16
)

var readinessGatedBenchDomains = []reducercontract.Domain{
	reducer.DomainAWSRelationshipMaterialization,
	reducer.DomainSecurityGroupReachabilityMaterialization,
	reducer.DomainEC2UsesProfileMaterialization,
}

type readinessGatedBenchState string

const (
	readinessGatedStateEmpty   readinessGatedBenchState = "empty"
	readinessGatedStatePartial readinessGatedBenchState = "partial"
	readinessGatedStateFull    readinessGatedBenchState = "full"
)

type readinessGatedBenchStats struct {
	queueDepth int
	phaseRows  int
	gateRows   int
}

func replaceExactCount(src, old, replacement string, wantCount int, label string) (string, error) {
	if got := strings.Count(src, old); got != wantCount {
		return "", fmt.Errorf("%s: expected %d occurrence(s), got %d", label, wantCount, got)
	}
	return strings.ReplaceAll(src, old, replacement), nil
}

func swapReadinessGatesToLegacy(query, prefix string) (string, error) {
	replacements := [][3]string{
		{reducerClaimReadinessCTEs(), reducerClaimReadinessRequirementsCTE(), prefix + " readiness CTE"},
		{
			reducerClaimReadinessGateSQL("stale", "supersede_readiness_req", "supersede_readiness_phase"),
			legacyReadinessGateSQL("stale", "stale.generation_id", "supersede_readiness_req", "supersede_readiness_phase"),
			prefix + " stale own-gen gate",
		},
		{
			reducerClaimReadinessGateForGenerationSQL("stale", "scope.active_generation_id", "supersede_active_readiness_req", "supersede_active_readiness_phase"),
			legacyReadinessGateSQL("stale", "scope.active_generation_id", "supersede_active_readiness_req", "supersede_active_readiness_phase"),
			prefix + " stale active-gen gate",
		},
	}
	q := query
	var err error
	for _, r := range replacements {
		if q, err = replaceExactCount(q, r[0], r[1], 1, r[2]); err != nil {
			return "", err
		}
	}
	return q, nil
}

// legacyClaimReducerWorkQuery reconstructs the pre-#11941 single-claim SQL
// (graph_projection_phase_state predicate) from claimReducerWorkQuery so
// BEFORE vs AFTER benchmarks run identical non-readiness SQL on the same DB.
func legacyClaimReducerWorkQuery() (string, error) {
	q, err := swapReadinessGatesToLegacy(claimReducerWorkQuery, "single-claim")
	if err != nil {
		return "", err
	}
	return replaceExactCount(
		q,
		reducerClaimReadinessGateSQL("fact_work_items", "readiness_req", "readiness_phase"),
		legacyReadinessGateSQL("fact_work_items", "fact_work_items.generation_id", "readiness_req", "readiness_phase"),
		1,
		"single-claim candidate readiness gate",
	)
}

// legacyClaimReducerWorkBatchQuery reconstructs the pre-#11941 batch-claim SQL
// (graph_projection_phase_state predicate) from claimReducerWorkBatchQuery so
// BEFORE vs AFTER benchmarks run identical non-readiness SQL on the same DB.
func legacyClaimReducerWorkBatchQuery() (string, error) {
	q, err := swapReadinessGatesToLegacy(claimReducerWorkBatchQuery, "batch-claim")
	if err != nil {
		return "", err
	}
	legacyMissing, ok := flipReadinessGateToExists(
		legacyReadinessGateSQL("w", "w.generation_id", "readiness_req", "readiness_phase"),
	)
	if !ok {
		return "", fmt.Errorf("flip legacy readiness gate failed")
	}
	return replaceExactCount(q, reducerClaimReadinessMissingPredicateSQL(), legacyMissing, 1, "batch-claim readiness_missing predicate")
}

func TestLegacyClaimQueriesSubstituteReadinessGatesCleanly(t *testing.T) {
	t.Parallel()

	legacySingle, err := legacyClaimReducerWorkQuery()
	if err != nil {
		t.Fatalf("legacyClaimReducerWorkQuery(): %v", err)
	}
	legacyBatch, err := legacyClaimReducerWorkBatchQuery()
	if err != nil {
		t.Fatalf("legacyClaimReducerWorkBatchQuery(): %v", err)
	}
	for name, q := range map[string]string{"legacy_single": legacySingle, "legacy_batch": legacyBatch} {
		if strings.Contains(q, "domain_readiness_gates") || strings.Contains(q, "reducer_claim_readiness_domains") {
			t.Fatalf("%s still references domain_readiness_gates or reducer_claim_readiness_domains", name)
		}
		if !strings.Contains(q, "graph_projection_phase_state") || !strings.Contains(q, "reducer_claim_readiness_requirements") {
			t.Fatalf("%s missing legacy graph_projection_phase_state predicate", name)
		}
	}
	for name, q := range map[string]string{"production_single": claimReducerWorkQuery, "production_batch": claimReducerWorkBatchQuery} {
		if !strings.Contains(q, "domain_readiness_gates") || !strings.Contains(q, "gate_class") {
			t.Fatalf("%s missing domain_readiness_gates gate_class lookup", name)
		}
	}
}

// BenchmarkReducerQueueClaimReadinessGated measures BEFORE (legacy
// graph_projection_phase_state readiness predicate) vs AFTER (trigger-maintained
// domain_readiness_gates covering PK lookup) on the same seeded PostgreSQL 18
// schema across empty, partial, and full readiness states for both Claim and
// ClaimBatch(limit=16). Skipped unless ESHU_REDUCER_CLAIM_BENCH_DSN or
// ESHU_POSTGRES_DSN is set.
func BenchmarkReducerQueueClaimReadinessGated(b *testing.B) {
	dsn := reducerClaimBenchmarkDSN()
	if dsn == "" {
		b.Skip("set ESHU_REDUCER_CLAIM_BENCH_DSN or ESHU_POSTGRES_DSN to run the readiness-gated claim benchmark")
	}
	legacySingle, err := legacyClaimReducerWorkQuery()
	if err != nil {
		b.Fatalf("build legacy single claim query: %v", err)
	}
	legacyBatch, err := legacyClaimReducerWorkBatchQuery()
	if err != nil {
		b.Fatalf("build legacy batch claim query: %v", err)
	}
	for _, state := range []readinessGatedBenchState{
		readinessGatedStateEmpty,
		readinessGatedStatePartial,
		readinessGatedStateFull,
	} {
		b.Run(string(state), func(b *testing.B) {
			runReadinessGatedStateBenchmarks(b, dsn, state, legacySingle, legacyBatch)
		})
	}
}

func runReadinessGatedStateBenchmarks(
	b *testing.B,
	dsn string,
	state readinessGatedBenchState,
	legacySingle, legacyBatch string,
) {
	b.Helper()

	ctx := context.Background()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		b.Fatalf("open postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	sqlConn, err := database.Conn(ctx)
	if err != nil {
		_ = database.Close()
		b.Fatalf("open dedicated postgres connection: %v", err)
	}
	conn := reducerClaimBenchmarkConn{conn: sqlConn}

	schemaName := fmt.Sprintf("drg_bench_%s_%d", state, time.Now().UnixNano())
	cleanup := func() {
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
		_ = sqlConn.Close()
		_ = database.Close()
	}
	if err := createReducerClaimBenchmarkSchema(ctx, conn, schemaName); err != nil {
		cleanup()
		b.Fatalf("create benchmark schema: %v", err)
	}
	defer cleanup()

	now := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	stats, err := seedReadinessGatedBenchmarkState(ctx, conn, state, now)
	if err != nil {
		b.Fatalf("seed readiness state %s: %v", state, err)
	}
	if _, err := conn.ExecContext(ctx, "VACUUM ANALYZE domain_readiness_gates"); err != nil {
		b.Fatalf("vacuum analyze domain_readiness_gates for %s: %v", state, err)
	}
	if err := analyzeReducerClaimBenchmarkTables(ctx, conn); err != nil {
		b.Fatalf("analyze benchmark tables for %s: %v", state, err)
	}

	wantSingle, wantBatch := 1, readinessGatedBenchBatchLimit
	if state == readinessGatedStateEmpty {
		wantSingle, wantBatch = 0, 0
	}

	claimNow := now.Add(time.Hour)
	b.Run("claim/before", func(b *testing.B) {
		benchReadinessGatedClaimQuery(b, ctx, conn, legacySingle, false, claimNow, wantSingle, stats)
	})
	b.Run("claim/after", func(b *testing.B) {
		benchReadinessGatedClaimQuery(b, ctx, conn, claimReducerWorkQuery, false, claimNow, wantSingle, stats)
	})
	b.Run("claim_batch_16/before", func(b *testing.B) {
		benchReadinessGatedClaimQuery(b, ctx, conn, legacyBatch, true, claimNow, wantBatch, stats)
	})
	b.Run("claim_batch_16/after", func(b *testing.B) {
		benchReadinessGatedClaimQuery(b, ctx, conn, claimReducerWorkBatchQuery, true, claimNow, wantBatch, stats)
	})
}

func benchReadinessGatedClaimQuery(
	b *testing.B,
	ctx context.Context,
	conn reducerClaimBenchmarkConn,
	query string,
	isBatch bool,
	claimNow time.Time,
	wantClaimed int,
	stats readinessGatedBenchStats,
) {
	b.Helper()

	var allDomains []string
	args := []any{claimNow, allDomains, "bench-reducer", claimNow.Add(time.Minute), false, 0, 0}
	if isBatch {
		args = append(args, readinessGatedBenchBatchLimit)
	}

	b.ReportAllocs()
	b.ResetTimer()

	claimedIDs := make([]string, 0, readinessGatedBenchBatchLimit)
	for i := 0; i < b.N; i++ {
		rows, err := conn.QueryContext(ctx, query, args...)
		if err != nil {
			b.Fatalf("claim query failed: %v", err)
		}
		claimedIDs = claimedIDs[:0]
		for rows.Next() {
			intent, err := scanReducerIntent(rows)
			if err != nil {
				_ = rows.Close()
				b.Fatalf("scan claimed intent: %v", err)
			}
			claimedIDs = append(claimedIDs, intent.IntentID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatalf("claim rows error: %v", err)
		}
		_ = rows.Close()

		if len(claimedIDs) != wantClaimed {
			b.Fatalf("claimed %d rows, want %d", len(claimedIDs), wantClaimed)
		}
		if len(claimedIDs) > 0 {
			b.StopTimer()
			if err := resetReadinessGatedBenchmarkWork(ctx, conn, claimedIDs, claimNow); err != nil {
				b.Fatalf("reset claimed work items: %v", err)
			}
			b.StartTimer()
		}
	}
	b.ReportMetric(float64(stats.queueDepth), "queue_depth")
	b.ReportMetric(float64(stats.phaseRows), "phase_rows")
	b.ReportMetric(float64(stats.gateRows), "gate_rows")
}

func resetReadinessGatedBenchmarkWork(
	ctx context.Context,
	database db.Executor,
	workItemIDs []string,
	now time.Time,
) error {
	_, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'pending',
    attempt_count = 0,
    lease_owner = NULL,
    claim_until = NULL,
    last_attempt_at = NULL,
    updated_at = created_at
WHERE work_item_id = ANY($1)`, array.StringArray(workItemIDs))
	if err != nil {
		return fmt.Errorf("reset readiness benchmark work items (%d, at %s): %w", len(workItemIDs), now.Format(time.RFC3339), err)
	}
	return nil
}

func seedReadinessGatedBenchmarkState(
	ctx context.Context,
	conn reducerClaimBenchmarkConn,
	state readinessGatedBenchState,
	now time.Time,
) (readinessGatedBenchStats, error) {
	if err := seedReducerClaimBenchmarkScopes(ctx, conn, readinessGatedBenchScopeCount, now); err != nil {
		return readinessGatedBenchStats{}, err
	}
	if err := seedReadinessGatedBenchmarkWorkItems(ctx, conn, now); err != nil {
		return readinessGatedBenchStats{}, err
	}
	if err := seedReadinessGatedBenchmarkPhases(ctx, conn, state, now); err != nil {
		return readinessGatedBenchStats{}, err
	}
	var stats readinessGatedBenchStats
	err := conn.conn.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM fact_work_items),
       (SELECT count(*) FROM graph_projection_phase_state),
       (SELECT count(*) FROM domain_readiness_gates)`).
		Scan(&stats.queueDepth, &stats.phaseRows, &stats.gateRows)
	return stats, err
}

func seedReadinessGatedBenchmarkWorkItems(ctx context.Context, database db.Executor, now time.Time) error {
	tuples := make([]string, 0, readinessGatedBenchScopeCount*len(readinessGatedBenchDomains))
	for s := 1; s <= readinessGatedBenchScopeCount; s++ {
		scopeID := fmt.Sprintf("scope-bench-%d", s)
		for dIdx, dom := range readinessGatedBenchDomains {
			tuples = append(tuples, fmt.Sprintf("(%d, %d, '%s', '%s')", s, dIdx+1, dom, reducerPlatformGraphConflictKey(dom, scopeID)))
		}
	}
	query := `
WITH domain_keys (scope_ordinal, domain_ordinal, domain, conflict_key) AS (
    VALUES ` + strings.Join(tuples, ", ") + `
),
units AS (SELECT generate_series(1, $1) AS unit_ordinal)
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT
    'drg-work-' || dk.scope_ordinal::text || '-' || u.unit_ordinal::text || '-' || dk.domain_ordinal::text,
    'scope-bench-' || dk.scope_ordinal::text,
    'generation-bench-' || dk.scope_ordinal::text,
    'reducer',
    dk.domain,
    $2,
    dk.conflict_key,
    'pending',
    0,
    jsonb_build_object(
        'entity_key', 'unit-rg-' || dk.scope_ordinal::text || '-' || u.unit_ordinal::text,
        'reason', 'readiness-gated-benchmark',
        'fact_id', 'drg-fact-' || dk.scope_ordinal::text || '-' || u.unit_ordinal::text || '-' || dk.domain_ordinal::text,
        'source_system', 'aws'
    ),
    $3::timestamptz + make_interval(secs => (dk.scope_ordinal * 100 + u.unit_ordinal * 3 + dk.domain_ordinal)::double precision / 1000.0),
    $3::timestamptz + make_interval(secs => (dk.scope_ordinal * 100 + u.unit_ordinal * 3 + dk.domain_ordinal)::double precision / 1000.0)
FROM domain_keys AS dk
CROSS JOIN units AS u`
	if _, err := database.ExecContext(ctx, query, readinessGatedBenchUnitsPerScope, reducerConflictDomainPlatformGraph, now); err != nil {
		return fmt.Errorf("insert readiness-gated work items: %w", err)
	}
	return nil
}

func seedReadinessGatedBenchmarkPhases(
	ctx context.Context,
	database db.Executor,
	state readinessGatedBenchState,
	now time.Time,
) error {
	if state == readinessGatedStateEmpty {
		return nil
	}

	readyStart := 1
	if state == readinessGatedStatePartial {
		// Scopes 1..128 sit at earlier updated_at with incomplete phases (1/3 SG
		// keyspaces, 1/2 EC2 scope prefixes, no unit cloud_resource_uid), so
		// Claim and ClaimBatch evaluate blocked ready=FALSE and missing gates.
		readyStart = readinessGatedBenchScopeCount/2 + 1
		if _, err := database.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
)
SELECT 'scope-bench-' || s::text, 'unit-rg-' || s::text || '-' || u::text,
       'generation-bench-' || s::text, 'generation-bench-' || s::text,
       'security_group_rule_uid', 'canonical_nodes_committed', $3::timestamptz, $3::timestamptz
FROM generate_series(1, $1::int) AS s
CROSS JOIN generate_series(1, $2::int) AS u
UNION ALL
SELECT 'scope-bench-' || s::text, 'ec2_instance_node_materialization:scope-bench-' || s::text,
       'generation-bench-' || s::text, 'generation-bench-' || s::text,
       'cloud_resource_uid', 'canonical_nodes_committed', $3::timestamptz, $3::timestamptz
FROM generate_series(1, $1::int) AS s`, readyStart-1, readinessGatedBenchUnitsPerScope, now); err != nil {
			return fmt.Errorf("insert partial-unready phase rows: %w", err)
		}
	}

	if _, err := database.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
)
SELECT 'scope-bench-' || s::text, 'unit-rg-' || s::text || '-' || u::text,
       'generation-bench-' || s::text, 'generation-bench-' || s::text,
       ks.keyspace, 'canonical_nodes_committed', $4::timestamptz, $4::timestamptz
FROM generate_series($1::int, $2::int) AS s
CROSS JOIN generate_series(1, $3::int) AS u
CROSS JOIN (VALUES ('cloud_resource_uid'), ('security_group_rule_uid'), ('security_group_endpoint_uid')) AS ks(keyspace)
UNION ALL
SELECT 'scope-bench-' || s::text, p.prefix || 'scope-bench-' || s::text,
       'generation-bench-' || s::text, 'generation-bench-' || s::text,
       'cloud_resource_uid', 'canonical_nodes_committed', $4::timestamptz, $4::timestamptz
FROM generate_series($1::int, $2::int) AS s
CROSS JOIN (VALUES ('ec2_instance_node_materialization:'), ('aws_resource_materialization:')) AS p(prefix)`,
		readyStart, readinessGatedBenchScopeCount, readinessGatedBenchUnitsPerScope, now); err != nil {
		return fmt.Errorf("insert ready phase rows: %w", err)
	}
	return nil
}
