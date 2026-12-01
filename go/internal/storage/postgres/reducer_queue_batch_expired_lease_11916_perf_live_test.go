// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11916 disposable PostgreSQL 18 scaled before/after EXPLAIN (ANALYZE, BUFFERS) x3 proof on >= 10,000-row fixtures with expired claimed/running holds, live leases, and active siblings comparing pre-11916 vs shipped ClaimBatch live_fence_keys and pre-11916 vs shipped SupersedeStaleReducerGenerations plans, buffers, index usage, and latency budgets; isolated schemas; under 5 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func derivePre11916BatchCandidate(t *testing.T, afterCand string) string {
	t.Helper()
	const preLiveFence = `live_fence_keys AS MATERIALIZED (
    SELECT DISTINCT conflict_domain, COALESCE(conflict_key, scope_id) AS ckey
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
)`
	shippedFence := reducerClaimLiveFenceKeysCTE()
	if got := strings.Count(afterCand, shippedFence); got != 1 {
		t.Fatalf("after candidate contains shipped live_fence_keys %d times, want 1", got)
	}
	q := strings.Replace(afterCand, shippedFence, preLiveFence, 1)
	for _, needle := range []string{
		"\n                AND live_fence_keys.work_item_id <> reps.work_item_id",
		"\n            AND live_fence_keys.work_item_id <> reps.work_item_id",
	} {
		if got := strings.Count(q, needle); got != 1 {
			t.Fatalf("after candidate contains %q %d times, want 1", strings.TrimSpace(needle), got)
		}
		q = strings.Replace(q, needle, "", 1)
	}
	return q
}

func derivePre11916SweepQuery(t *testing.T, afterSweep string) string {
	t.Helper()
	q := afterSweep
	if got := strings.Count(q, supersedeInactiveReducerSweepableStatusSQL); got != 3 {
		t.Fatalf("shipped sweep contains sweepable status predicate %d times, want 3", got)
	}
	q = strings.ReplaceAll(q, supersedeInactiveReducerSweepableStatusSQL, "stale.status IN ('pending', 'retrying', 'failed', 'dead_letter')")

	expiredReadinessArm := supersedeInactiveReducerExpiredHoldSQL + "\n            OR "
	if got := strings.Count(q, expiredReadinessArm); got != 1 {
		t.Fatalf("shipped sweep contains expired readiness arm %d times, want 1", got)
	}
	q = strings.Replace(q, expiredReadinessArm, "", 1)

	olderSiblingNew := "AND (older_sibling.status IN ('pending', 'retrying', 'failed', 'dead_letter')\n" +
		"                    OR (older_sibling.status IN ('claimed', 'running') AND (older_sibling.claim_until IS NULL OR older_sibling.claim_until <= $1)))"
	if got := strings.Count(q, olderSiblingNew); got != 1 {
		t.Fatalf("shipped sweep contains older_sibling expired arm %d times, want 1", got)
	}
	q = strings.Replace(q, olderSiblingNew, "AND older_sibling.status IN ('pending', 'retrying', 'failed', 'dead_letter')", 1)

	leaseNulls := "        lease_owner = NULL,\n        claim_until = NULL,\n"
	if got := strings.Count(q, leaseNulls); got != 1 {
		t.Fatalf("shipped sweep contains lease_owner/claim_until clear %d times, want 1", got)
	}
	q = strings.Replace(q, leaseNulls, "", 1)

	clearCTE := ",\n" + supersededStaleReducerLeaseClearCTE
	if got := strings.Count(q, clearCTE); got != 1 {
		t.Fatalf("shipped sweep contains lease clear CTE %d times, want 1", got)
	}
	q = strings.Replace(q, clearCTE, "", 1)
	return q
}

func seedClaimBatch11916ExplainFixture(t *testing.T, ctx context.Context, db *sql.DB, now, clock time.Time) int {
	t.Helper()
	seedGateScope(t, ctx, db, "scope-11916-perf-claim", "gen-11916-perf-claim", now)
	expiredAt := clock.Add(-15 * time.Minute)
	attemptAt := now.Add(time.Minute)

	// 5,000 active pending keys x 2 rows = 10,000 pending rows.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT format('pclaim-pend-%05s-%s', k, r), 'scope-11916-perf-claim', 'gen-11916-perf-claim',
       'reducer',
       CASE WHEN k % 2 = 0 THEN 'supply_chain_impact' ELSE 'workload_materialization' END,
       'scope', format('pclaim-key-%05s', k), 'pending', 0,
       jsonb_build_object('source_system', 'git', 'entity_key', format('pc-%05s-%s', k, r)),
       $1::timestamptz + ((k * 2 + r) * interval '1 millisecond'),
       $1::timestamptz + ((k * 2 + r) * interval '1 millisecond')
FROM generate_series(0, 4999) AS k
CROSS JOIN generate_series(0, 1) AS r`, now)

	// 200 live-leased keys (staggered claim_until > clock) + pending sibling each = 400 rows.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('pclaim-live-%03s', k), 'scope-11916-perf-claim', 'gen-11916-perf-claim',
       'reducer', 'workload_materialization', 'scope', format('pclaim-live-key-%03s', k),
       CASE WHEN k % 2 = 0 THEN 'claimed' ELSE 'running' END,
       1, 'perf-live-owner', $1::timestamptz + ((k + 1) * interval '30 seconds'), $2::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('pl-%03s', k)), $3::timestamptz, $3::timestamptz
FROM generate_series(0, 199) AS k
UNION ALL
SELECT format('pclaim-live-sib-%03s', k), 'scope-11916-perf-claim', 'gen-11916-perf-claim',
       'reducer', 'workload_materialization', 'scope', format('pclaim-live-key-%03s', k),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('pls-%03s', k)), $3::timestamptz, $3::timestamptz
FROM generate_series(0, 199) AS k`, clock, attemptAt, now)

	// 150 expired holds (75 unready aws_cloud_image_materialization + 75 ready workload_materialization)
	// + pending sibling each = 300 rows.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('pclaim-exp-%03s', k), 'scope-11916-perf-claim', 'gen-11916-perf-claim',
       'reducer',
       CASE WHEN k < 75 THEN 'aws_cloud_image_materialization' ELSE 'workload_materialization' END,
       'scope', format('pclaim-exp-key-%03s', k),
       CASE WHEN k % 2 = 0 THEN 'claimed' ELSE 'running' END,
       1, 'perf-dead-owner', $1::timestamptz - (k * interval '1 second'), $2::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('pe-%03s', k)), $3::timestamptz, $3::timestamptz
FROM generate_series(0, 149) AS k
UNION ALL
SELECT format('pclaim-exp-sib-%03s', k), 'scope-11916-perf-claim', 'gen-11916-perf-claim',
       'reducer', 'workload_materialization', 'scope', format('pclaim-exp-key-%03s', k),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('pes-%03s', k)), $3::timestamptz, $3::timestamptz
FROM generate_series(0, 149) AS k`, expiredAt, attemptAt, now)

	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_item_leases (
    work_item_id, stage, scope_id, conflict_domain, conflict_key,
    lease_owner, claim_until, last_attempt_at
)
SELECT work_item_id, stage, scope_id, conflict_domain, conflict_key,
       lease_owner, claim_until, last_attempt_at
FROM fact_work_items
WHERE stage = 'reducer' AND status IN ('claimed', 'running')`)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_item_leases`)

	var total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items`).Scan(&total); err != nil {
		t.Fatalf("count claim perf rows: %v", err)
	}
	return total
}

func seedSweep11916ExplainFixture(t *testing.T, ctx context.Context, db *sql.DB, now, clock time.Time) (int, int) {
	t.Helper()
	expiredAt := clock.Add(-15 * time.Minute)
	attemptAt := now.Add(time.Minute)

	// 50 active scopes with 8,000 active-generation rows (6,000 pending, 1,800 succeeded, 200 live claimed).
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('psweep-act-%02s', s), 'cloud', 'aws', format('psweep-act-%02s', s), NULL,
       'aws', format('psweep-act-%02s', s), $1, $1, 'active',
       format('gen-act-psweep-%02s', s), '{}'::jsonb
FROM generate_series(0, 49) AS s`, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-act-psweep-%02s', s), format('psweep-act-%02s', s),
       'snapshot', 'perf', $1, $1, 'active', $1, NULL, '{}'::jsonb
FROM generate_series(0, 49) AS s`, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('psweep-act-row-%02s-%03s', s, i), format('psweep-act-%02s', s),
       format('gen-act-psweep-%02s', s), 'reducer', 'workload_materialization',
       'platform_graph', format('psweep-act-key-%02s-%03s', s, i),
       CASE
           WHEN i < 120 THEN 'pending'
           WHEN i < 156 THEN 'succeeded'
           ELSE 'claimed'
       END,
       CASE WHEN i >= 156 THEN 1 ELSE 0 END,
       CASE WHEN i >= 156 THEN 'live-act-owner' ELSE NULL::text END,
       CASE WHEN i >= 156 THEN $1::timestamptz + ((s * 4 + i) * interval '10 seconds') ELSE NULL::timestamptz END,
       CASE WHEN i >= 156 THEN $2::timestamptz ELSE NULL::timestamptz END,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('ar-%02s-%03s', s, i)),
       $3::timestamptz, $3::timestamptz
FROM generate_series(0, 49) AS s
CROSS JOIN generate_series(0, 159) AS i`, clock, attemptAt, now)

	// 40 re-pended stale scopes: 1,500 stale unleased + 300 stale expired holds + 200 stale live leases.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('psweep-stale-%02s', s), 'cloud', 'aws', format('psweep-stale-%02s', s), NULL,
       'aws', format('psweep-stale-%02s', s), $1::timestamptz, $1::timestamptz, 'active',
       format('gen-new-psweep-%02s', s), '{}'::jsonb
FROM generate_series(0, 39) AS s`, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-new-psweep-%02s', s), format('psweep-stale-%02s', s),
       'snapshot', 'perf', $1::timestamptz, $1::timestamptz, 'active', $1::timestamptz, NULL::timestamptz, '{}'::jsonb
FROM generate_series(0, 39) AS s
UNION ALL
SELECT format('gen-old-psweep-%02s', s), format('psweep-stale-%02s', s),
       'snapshot', 'perf', $2::timestamptz, $2::timestamptz, 'superseded', $2::timestamptz, $1::timestamptz, '{}'::jsonb
FROM generate_series(0, 39) AS s`, now, now.Add(-24*time.Hour))
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('psweep-old-pend-%04s', i), format('psweep-stale-%02s', i % 40),
       format('gen-old-psweep-%02s', i % 40), 'reducer', 'supply_chain_impact',
       'platform_graph', format('psweep-old-pend-key-%04s', i),
       CASE WHEN i % 4 = 0 THEN 'retrying' ELSE 'pending' END,
       0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('op-%04s', i)),
       $1::timestamptz, $1::timestamptz
FROM generate_series(0, 1499) AS i
UNION ALL
SELECT format('psweep-old-exp-%03s', i), format('psweep-stale-%02s', i % 40),
       format('gen-old-psweep-%02s', i % 40), 'reducer', 'aws_cloud_image_materialization',
       'platform_graph', format('psweep-old-exp-key-%03s', i),
       CASE WHEN i % 2 = 0 THEN 'claimed' ELSE 'running' END,
       1, 'dead-sweep-owner', $2::timestamptz - (i * interval '1 second'), $3::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('oe-%03s', i)),
       $1::timestamptz, $1::timestamptz
FROM generate_series(0, 299) AS i
UNION ALL
SELECT format('psweep-old-live-%03s', i), format('psweep-stale-%02s', i % 40),
       format('gen-old-psweep-%02s', i % 40), 'reducer', 'workload_materialization',
       'platform_graph', format('psweep-old-live-key-%03s', i),
       CASE WHEN i % 2 = 0 THEN 'claimed' ELSE 'running' END,
       1, 'live-stale-owner', $4::timestamptz + ((i + 1) * interval '15 seconds'), $3::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('ol-%03s', i)),
       $1::timestamptz, $1::timestamptz
FROM generate_series(0, 199) AS i`, now.Add(-2*time.Hour), expiredAt, attemptAt, clock)

	// 100 retired NULL-active superseded scopes with expired running holds.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('psweep-ret-%03s', s), 'repository', 'osv', format('psweep-ret-%03s', s), NULL,
       'osv', format('psweep-ret-%03s', s), $1::timestamptz, $1::timestamptz, 'active', NULL, '{}'::jsonb
FROM generate_series(0, 99) AS s`, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-ret-psweep-%03s', s), format('psweep-ret-%03s', s),
       'snapshot', 'retired', $1::timestamptz, $1::timestamptz, 'superseded', $1::timestamptz, $1::timestamptz, '{}'::jsonb
FROM generate_series(0, 99) AS s`, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('psweep-ret-exp-%03s', s), format('psweep-ret-%03s', s),
       format('gen-ret-psweep-%03s', s), 'reducer', 'aws_cloud_image_materialization',
       'scope', format('psweep-ret-%03s', s), 'running', 1, 'dead-ret-owner',
       $1::timestamptz - (s * interval '1 second'), $2::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('re-%03s', s)),
       $3::timestamptz, $3::timestamptz
FROM generate_series(0, 99) AS s`, expiredAt, attemptAt, now.Add(-2*time.Hour))

	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_item_leases (
    work_item_id, stage, scope_id, conflict_domain, conflict_key,
    lease_owner, claim_until, last_attempt_at
)
SELECT work_item_id, stage, scope_id, conflict_domain, conflict_key,
       lease_owner, claim_until, last_attempt_at
FROM fact_work_items
WHERE stage = 'reducer' AND status IN ('claimed', 'running')`)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_item_leases`)
	mustExecGateArgs(t, ctx, db, `ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	var totalWork, totalLeases int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items`).Scan(&totalWork); err != nil {
		t.Fatalf("count sweep perf work rows: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_item_leases`).Scan(&totalLeases); err != nil {
		t.Fatalf("count sweep perf lease rows: %v", err)
	}
	return totalWork, totalLeases
}

// TestClaimBatchExpiredLeaseFenceExplainBeforeAfter11916Live measures before-
// shape vs after-shape ClaimBatch live_fence_keys on a >= 10,000-row fixture
// with expired holds present via EXPLAIN (ANALYZE, BUFFERS) x3, verifying
// index usage on fact_work_items_reducer_live_lease_uniq and latency budget.
func TestClaimBatchExpiredLeaseFenceExplainBeforeAfter11916Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 ClaimBatch EXPLAIN proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	clock := now.Add(2 * time.Hour)
	totalRows := seedClaimBatch11916ExplainFixture(t, ctx, db, now, clock)
	if totalRows < 10000 {
		t.Fatalf("seeded %d rows, want >= 10000", totalRows)
	}

	afterCand, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT from claimReducerWorkBatchQuery")
	}
	beforeCand := derivePre11916BatchCandidate(t, afterCand)
	candArgs := []any{clock, nil, "n/a", clock.Add(time.Hour), false, 0, 0, 8}
	fullArgs := []any{clock, nil, "perf-11916-worker", clock.Add(time.Hour), false, 0, 0, 8}

	beforeStats := runExplain3x11916(t, ctx, db, beforeCand, candArgs)
	afterStats := runExplain3x11916(t, ctx, db, afterCand, candArgs)
	fullStats := runExplain3x11916(t, ctx, db, claimReducerWorkBatchQuery, fullArgs)

	fenceSection := planCTESection(t, afterStats.lastPlan, "live_fence_keys")
	fenceJoined := strings.Join(fenceSection, "\n")

	t.Logf("ClaimBatch 11916 EXPLAIN x3 (rows=%d):", totalRows)
	t.Logf("  before-candidate (claim_until>$1): times_ms=%v p50=%.3fms p95=%.3fms %s",
		beforeStats.timesMS, beforeStats.p50MS, beforeStats.p95MS, beforeStats.rootBuffers)
	t.Logf("  after-candidate  (#11916 shipped): times_ms=%v p50=%.3fms p95=%.3fms %s",
		afterStats.timesMS, afterStats.p50MS, afterStats.p95MS, afterStats.rootBuffers)
	t.Logf("  after-full-claim (#11916 shipped): times_ms=%v p50=%.3fms p95=%.3fms %s",
		fullStats.timesMS, fullStats.p50MS, fullStats.p95MS, fullStats.rootBuffers)
	t.Logf("  after CTE live_fence_keys plan:\n%s", fenceJoined)

	if !strings.Contains(fenceJoined, "Index Scan") {
		t.Fatalf("after CTE live_fence_keys did not use an index scan:\n%s", fenceJoined)
	}
	if strings.Contains(fenceJoined, "Seq Scan on fact_work_items") {
		t.Fatalf("after CTE live_fence_keys regressed to Seq Scan on fact_work_items:\n%s", fenceJoined)
	}
	const claimBudgetMS = 500.0
	if afterStats.p50MS > claimBudgetMS || fullStats.p50MS > claimBudgetMS {
		t.Fatalf("ClaimBatch p50 exceeded %.0f ms budget: after-candidate=%.3f ms after-full=%.3f ms",
			claimBudgetMS, afterStats.p50MS, fullStats.p50MS)
	}
}

// TestSupersedeSweepExpiredHoldExplainBeforeAfter11916Live measures before-shape
// vs after-shape supersedeStaleReducerGenerationsQuery via EXPLAIN (ANALYZE,
// BUFFERS) x3 on a >= 10,000-row fact_work_items + fact_work_item_leases fixture
// with expired stale-generation holds, live leases, and active-generation rows.
func TestSupersedeSweepExpiredHoldExplainBeforeAfter11916Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 sweep EXPLAIN proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	clock := now.Add(2 * time.Hour)
	totalWork, totalLeases := seedSweep11916ExplainFixture(t, ctx, db, now, clock)
	if totalWork < 10000 {
		t.Fatalf("seeded %d work rows, want >= 10000", totalWork)
	}

	beforeSweep := derivePre11916SweepQuery(t, supersedeStaleReducerGenerationsQuery)
	boundedArgs := []any{clock, nil, DefaultStaleReducerSweepLimit, ""}
	fullArgs := []any{clock, nil, 2500, ""}

	beforeBounded := runExplain3x11916(t, ctx, db, beforeSweep, boundedArgs)
	afterBounded := runExplain3x11916(t, ctx, db, supersedeStaleReducerGenerationsQuery, boundedArgs)
	beforeFull := runExplain3x11916(t, ctx, db, beforeSweep, fullArgs)
	afterFull := runExplain3x11916(t, ctx, db, supersedeStaleReducerGenerationsQuery, fullArgs)

	beforeFullRows := fullClaimUpdateRows(t, beforeFull.lastPlan)
	afterFullRows := fullClaimUpdateRows(t, afterFull.lastPlan)
	afterFullJoined := strings.Join(afterFull.lastPlan, "\n")
	leaseClearSection := planCTESection(t, afterFull.lastPlan, "superseded_stale_reducer_leases_cleared")

	t.Logf("SupersedeSweep 11916 EXPLAIN x3 (work_rows=%d lease_rows=%d):", totalWork, totalLeases)
	t.Logf("  bounded(limit=%d) before: times_ms=%v p50=%.3fms p95=%.3fms %s",
		DefaultStaleReducerSweepLimit, beforeBounded.timesMS, beforeBounded.p50MS, beforeBounded.p95MS, beforeBounded.rootBuffers)
	t.Logf("  bounded(limit=%d) after:  times_ms=%v p50=%.3fms p95=%.3fms %s",
		DefaultStaleReducerSweepLimit, afterBounded.timesMS, afterBounded.p50MS, afterBounded.p95MS, afterBounded.rootBuffers)
	t.Logf("  full(limit=2500) before: times_ms=%v p50=%.3fms p95=%.3fms updated=%d %s",
		beforeFull.timesMS, beforeFull.p50MS, beforeFull.p95MS, beforeFullRows, beforeFull.rootBuffers)
	t.Logf("  full(limit=2500) after:  times_ms=%v p50=%.3fms p95=%.3fms updated=%d %s",
		afterFull.timesMS, afterFull.p50MS, afterFull.p95MS, afterFullRows, afterFull.rootBuffers)
	t.Logf("  after CTE superseded_stale_reducer_leases_cleared plan:\n%s", strings.Join(leaseClearSection, "\n"))

	if beforeFullRows != 1500 {
		t.Fatalf("before-shape sweep updated %d rows, want 1500 (unleased stale rows only)", beforeFullRows)
	}
	if afterFullRows != 1900 {
		t.Fatalf("after-shape sweep updated %d rows, want 1900 (1500 unleased + 400 expired stale holds)", afterFullRows)
	}
	if !strings.Contains(afterFullJoined, "Delete on fact_work_item_leases") {
		t.Fatalf("after-shape sweep plan missing Delete on fact_work_item_leases:\n%s", afterFullJoined)
	}
	const sweepBoundedBudgetMS = 500.0
	if afterBounded.p50MS > sweepBoundedBudgetMS {
		t.Fatalf("bounded sweep(limit=%d) p50=%.3f ms exceeded %.0f ms budget",
			DefaultStaleReducerSweepLimit, afterBounded.p50MS, sweepBoundedBudgetMS)
	}
}
