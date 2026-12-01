// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type scaleContention11916Fixture struct {
	liveIntents     []reducercontract.Intent
	wantSwept       int
	wantClaimed     int
	totalSeededRows int
}

func seedAtScaleContention11916Fixture(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now, expiredAt, liveUntil, attemptAt time.Time,
) scaleContention11916Fixture {
	t.Helper()
	const (
		staleScopes      = 100 // 100 expired unready holds + 100 active siblings + 2500 stale pending
		stalePendingEach = 25
		retiredScopes    = 200 // 200 retired NULL-active expired running holds
		hotKeys          = 100 // 100 ready expired holds + 40 shadowed pending siblings each
		hotSiblingsEach  = 40
		liveStaleScopes  = 10 // 10 live stale leases + 100 fenced active siblings each
		liveActiveKeys   = 10 // 10 live active leases + 100 fenced active siblings each
		liveSiblingsEach = 100
		disjointKeys     = 500 // 500 disjoint active keys x 3 rows (1 representative + 2 shadowed)
		disjointPerKey   = 3
		hbOwner          = "scale-hb-owner"
	)

	// 1. Re-pended stale scopes: gen-old (superseded) + gen-active (active).
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('s11916-stale-%03s', g), 'cloud', 'aws', format('s11916-stale-%03s', g), NULL,
       'aws', format('s11916-stale-%03s', g), $1, $1, 'active',
       format('gen-active-s11916-stale-%03s', g), '{}'::jsonb
FROM generate_series(0, $2 - 1) AS g`, now, staleScopes)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-active-s11916-stale-%03s', g), format('s11916-stale-%03s', g),
       'snapshot', 'scale', $1::timestamptz, $1::timestamptz, 'active', $1::timestamptz, NULL::timestamptz, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g
UNION ALL
SELECT format('gen-old-s11916-stale-%03s', g), format('s11916-stale-%03s', g),
       'snapshot', 'scale', $3::timestamptz, $3::timestamptz, 'superseded', $3::timestamptz, $1::timestamptz, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g`, now, staleScopes, now.Add(-24*time.Hour))

	// Expired unready stale holds (mix of claimed/running) + active siblings + stale pending backlog.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('sc-stale-exp-%03s', g), format('s11916-stale-%03s', g),
       format('gen-old-s11916-stale-%03s', g), 'reducer', 'aws_cloud_image_materialization',
       'scope', format('s11916-stale-%03s', g),
       CASE WHEN g % 2 = 0 THEN 'claimed' ELSE 'running' END,
       1, 'dead-stale-scale', $1::timestamptz, $2::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('img-%03s', g)),
       $3::timestamptz, $3::timestamptz
FROM generate_series(0, $4::int - 1) AS g
UNION ALL
SELECT format('sc-stale-sib-%03s', g), format('s11916-stale-%03s', g),
       format('gen-active-s11916-stale-%03s', g), 'reducer', 'workload_materialization',
       'scope', format('s11916-stale-%03s', g),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('sib-%03s', g)),
       $5::timestamptz, $5::timestamptz + (g * interval '1 millisecond')
FROM generate_series(0, $4::int - 1) AS g
UNION ALL
SELECT format('sc-stale-pend-%03s-%02s', g, j), format('s11916-stale-%03s', g),
       format('gen-old-s11916-stale-%03s', g), 'reducer', 'supply_chain_impact',
       'platform_graph', format('stale-bg-key-%03s-%02s', g, j),
       CASE WHEN j % 3 = 0 THEN 'retrying' ELSE 'pending' END,
       0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('sp-%03s-%02s', g, j)),
       $3::timestamptz, $3::timestamptz + ((g * $6::int + j) * interval '1 millisecond')
FROM generate_series(0, $4::int - 1) AS g
CROSS JOIN generate_series(0, $6::int - 1) AS j`,
		expiredAt, attemptAt, now.Add(-2*time.Hour), staleScopes, now, stalePendingEach)

	// 2. Retired NULL-active superseded scopes with expired running holds.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('s11916-ret-%03s', g), 'repository', 'osv', format('s11916-ret-%03s', g), NULL,
       'osv', format('s11916-ret-%03s', g), $1::timestamptz, $1::timestamptz, 'active', NULL, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g`, now, retiredScopes)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-ret-s11916-%03s', g), format('s11916-ret-%03s', g),
       'snapshot', 'retired', $1::timestamptz, $1::timestamptz, 'superseded', $1::timestamptz, $1::timestamptz, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g`, now, retiredScopes)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('sc-ret-exp-%03s', g), format('s11916-ret-%03s', g),
       format('gen-ret-s11916-%03s', g), 'reducer', 'aws_cloud_image_materialization',
       'scope', format('s11916-ret-%03s', g), 'running', 1, 'dead-ret-scale', $1::timestamptz, $2::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', format('ret-%03s', g)),
       $3::timestamptz, $3::timestamptz
FROM generate_series(0, $4::int - 1) AS g`,
		expiredAt, attemptAt, now.Add(-2*time.Hour), retiredScopes)

	// 3. Hot shared conflict keys + disjoint active keys on active scope s11916-hot.
	seedGateScope(t, ctx, db, "s11916-hot", "gen-s11916-hot", now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT format('sc-hot-exp-%03s', k), 's11916-hot', 'gen-s11916-hot', 'reducer',
       'workload_materialization', 'platform_graph', format('hot-key-%03s', k),
       'claimed', 1, 'dead-hot-scale', $1::timestamptz, $2::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('hot-exp-%03s', k)),
       $3::timestamptz, $3::timestamptz + (k * interval '1 millisecond')
FROM generate_series(0, $4::int - 1) AS k
UNION ALL
SELECT format('sc-hot-sib-%03s-%02s', k, s), 's11916-hot', 'gen-s11916-hot', 'reducer',
       'deployment_mapping', 'platform_graph', format('hot-key-%03s', k),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', format('hot-sib-%03s-%02s', k, s)),
       $3::timestamptz, $3::timestamptz + ((k * $5::int + s + 1) * interval '1 millisecond')
FROM generate_series(0, $4::int - 1) AS k
CROSS JOIN generate_series(0, $5::int - 1) AS s
UNION ALL
SELECT format('sc-disj-%03s-%s', k, r), 's11916-hot', 'gen-s11916-hot', 'reducer',
       CASE (k % 3)
           WHEN 0 THEN 'workload_materialization'
           WHEN 1 THEN 'deployment_mapping'
           ELSE 'supply_chain_impact'
       END,
       'platform_graph', format('disj-key-%03s', k),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', CASE WHEN k % 2 = 0 THEN 'git' ELSE 'aws' END,
                          'entity_key', format('disj-%03s-%s', k, r)),
       $3::timestamptz, $3::timestamptz + ((k * $7::int + r) * interval '1 millisecond')
FROM generate_series(0, $6::int - 1) AS k
CROSS JOIN generate_series(0, $7::int - 1) AS r`,
		expiredAt, attemptAt, now, hotKeys, hotSiblingsEach, disjointKeys, disjointPerKey)

	// 4. Live leases (10 on superseded generations + 10 on active scope) + 100 fenced siblings each.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT 's11916-live-stale-' || lpad(g::text, 2, '0'), 'cloud', 'aws',
       's11916-live-stale-' || lpad(g::text, 2, '0'), NULL,
       'aws', 's11916-live-stale-' || lpad(g::text, 2, '0'), $1::timestamptz, $1::timestamptz, 'active',
       'gen-active-s11916-live-' || lpad(g::text, 2, '0'), '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g`, now, liveStaleScopes)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT 'gen-active-s11916-live-' || lpad(g::text, 2, '0'), 's11916-live-stale-' || lpad(g::text, 2, '0'),
       'snapshot', 'live', $1::timestamptz, $1::timestamptz, 'active', $1::timestamptz, NULL::timestamptz, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g
UNION ALL
SELECT 'gen-old-s11916-live-' || lpad(g::text, 2, '0'), 's11916-live-stale-' || lpad(g::text, 2, '0'),
       'snapshot', 'live', $3::timestamptz, $3::timestamptz, 'superseded', $3::timestamptz, $1::timestamptz, '{}'::jsonb
FROM generate_series(0, $2::int - 1) AS g`, now, liveStaleScopes, now.Add(-24*time.Hour))
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, last_attempt_at,
    payload, created_at, updated_at
)
SELECT 'sc-live-stale-' || lpad(g::text, 2, '0'), 's11916-live-stale-' || lpad(g::text, 2, '0'),
       'gen-old-s11916-live-' || lpad(g::text, 2, '0'), 'reducer', 'workload_materialization',
       'scope', 's11916-live-stale-' || lpad(g::text, 2, '0'), 'running', 1, $1::text, $2::timestamptz, $3::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', 'ls-' || lpad(g::text, 2, '0')),
       $4::timestamptz, $4::timestamptz
FROM generate_series(0, $5::int - 1) AS g
UNION ALL
SELECT 'sc-live-stale-sib-' || lpad(g::text, 2, '0') || '-' || lpad(s::text, 3, '0'),
       's11916-live-stale-' || lpad(g::text, 2, '0'),
       'gen-active-s11916-live-' || lpad(g::text, 2, '0'), 'reducer', 'workload_materialization',
       'scope', 's11916-live-stale-' || lpad(g::text, 2, '0'), 'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'aws', 'entity_key', 'lss-' || lpad(g::text, 2, '0') || '-' || lpad(s::text, 3, '0')),
       $4::timestamptz, $4::timestamptz + (s * interval '1 millisecond')
FROM generate_series(0, $5::int - 1) AS g
CROSS JOIN generate_series(0, $6::int - 1) AS s
UNION ALL
SELECT 'sc-live-act-' || lpad(g::text, 2, '0'), 's11916-hot', 'gen-s11916-hot', 'reducer',
       'workload_materialization', 'platform_graph', 'live-act-key-' || lpad(g::text, 2, '0'),
       'running', 1, $1::text, $2::timestamptz, $3::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', 'la-' || lpad(g::text, 2, '0')),
       $4::timestamptz, $4::timestamptz
FROM generate_series(0, $7::int - 1) AS g
UNION ALL
SELECT 'sc-live-act-sib-' || lpad(g::text, 2, '0') || '-' || lpad(s::text, 3, '0'),
       's11916-hot', 'gen-s11916-hot', 'reducer',
       'deployment_mapping', 'platform_graph', 'live-act-key-' || lpad(g::text, 2, '0'),
       'pending', 0, NULL::text, NULL::timestamptz, NULL::timestamptz,
       jsonb_build_object('source_system', 'git', 'entity_key', 'las-' || lpad(g::text, 2, '0') || '-' || lpad(s::text, 3, '0')),
       $4::timestamptz, $4::timestamptz + (s * interval '1 millisecond')
FROM generate_series(0, $7::int - 1) AS g
CROSS JOIN generate_series(0, $6::int - 1) AS s`,
		hbOwner, liveUntil, attemptAt, now, liveStaleScopes, liveSiblingsEach, liveActiveKeys)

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

	var total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items`).Scan(&total); err != nil {
		t.Fatalf("count seeded fact_work_items: %v", err)
	}
	liveIntents := make([]reducercontract.Intent, 0, liveStaleScopes+liveActiveKeys)
	ts := attemptAt
	for i := 0; i < liveStaleScopes; i++ {
		liveIntents = append(liveIntents, reducercontract.Intent{
			IntentID:  fmt.Sprintf("sc-live-stale-%02d", i),
			ClaimedAt: &ts,
		})
	}
	for i := 0; i < liveActiveKeys; i++ {
		liveIntents = append(liveIntents, reducercontract.Intent{
			IntentID:  fmt.Sprintf("sc-live-act-%02d", i),
			ClaimedAt: &ts,
		})
	}
	return scaleContention11916Fixture{
		liveIntents:     liveIntents,
		wantSwept:       staleScopes + staleScopes*stalePendingEach + retiredScopes,
		wantClaimed:     staleScopes + hotKeys + disjointKeys,
		totalSeededRows: total,
	}
}

type explainRun11916Stats struct {
	timesMS     []float64
	p50MS       float64
	p95MS       float64
	sharedHit   int
	sharedRead  int
	rootBuffers string
	lastPlan    []string
}

var (
	buffersSharedHitRe  = regexp.MustCompile(`shared hit=(\d+)`)
	buffersSharedReadRe = regexp.MustCompile(`read=(\d+)`)
)

func runExplain3x11916(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	query string,
	args []any,
) explainRun11916Stats {
	t.Helper()
	var (
		times []float64
		last  []string
	)
	for i := 0; i < 3; i++ {
		plan := explainAnalyzeRollback(t, ctx, db, query, args)
		last = plan
		raw := strings.TrimSuffix(planExecutionTime(plan), " ms")
		ms, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			t.Fatalf("parse execution time %q: %v", raw, err)
		}
		times = append(times, ms)
	}
	sorted := append([]float64(nil), times...)
	sort.Float64s(sorted)
	rootBuf := "none"
	hit, read := 0, 0
	for _, line := range last {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Planning:") {
			break
		}
		if strings.HasPrefix(trimmed, "Buffers:") {
			rootBuf = trimmed
			if m := buffersSharedHitRe.FindStringSubmatch(trimmed); m != nil {
				hit, _ = strconv.Atoi(m[1])
			}
			if m := buffersSharedReadRe.FindStringSubmatch(trimmed); m != nil {
				read, _ = strconv.Atoi(m[1])
			}
			break
		}
	}
	return explainRun11916Stats{
		timesMS:     times,
		p50MS:       sorted[len(sorted)/2],
		p95MS:       sorted[len(sorted)-1],
		sharedHit:   hit,
		sharedRead:  read,
		rootBuffers: rootBuf,
		lastPlan:    last,
	}
}
