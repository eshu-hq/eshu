// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceSummaryStampedScaleLive is the #12438 scaled-perf
// and accuracy guard at production owner cardinality: on a disposable
// Postgres seeded with 44,000 CloudResource owner rows across four
// account scopes (33,000 live in the active generation and 11,000 in a
// superseded one, distributed across every scope, matching the live
// fleet's 43,936 owner rows and 33,908 live rows) plus filler scopes
// and generations so the scope-side joins plan as probes instead of
// per-row sequential scans, the exact stamped summary builder SQL and
// the exact legacy fact-join builder SQL run the same non-origin
// shapes (account_id, provider, resource_type) after the production
// stamp backfill stamps every row. The test requires identical groups
// and totals, requires the stamped plan to touch no fact_records heap
// and no sequential scan of the scope tables, and asserts the stamped
// warm median stays inside the 300 ms budget the summary must meet:
// because the stamped path never reads fact_records, its cost scales
// with owner rows only, so the budget is meaningful at this
// cardinality. The same-machine legacy medians are recorded for
// context but not asserted: the disposable fact heap holds only the
// 44,000 winning facts, while the production legacy cost is per-row
// heap probes into a fact_records relation roughly 940x the owner
// table's size, so the local before/after ordering inverts
// production. Absolute production latency on production hardware,
// cache, and load is still measured post-deploy in the #12415
// validation (check 6); this test pins accuracy, query shape, plan,
// and the 300 ms owner-side budget at production owner cardinality.
func TestCloudResourceSummaryStampedScaleLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	const (
		ownerRows = 44000
		liveRows  = 33000
	)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.80q: %v", query, err)
		}
	}
	// Four account scopes, each with a superseded generation and an
	// active one. Row n (1..44000) lands in scope n%%4, and every fourth
	// row's winning fact sits in the superseded generation, leaving
	// exactly 33,000 live rows.
	exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'aws:cloud:10000000000' || s || ':us-east-1:s3', 'aws_cloud', 'aws', 'aws:10000000000' || s, 'aws',
       'aws:cloud:10000000000' || s || ':us-east-1:s3', now(), now(), 'active', NULL
FROM generate_series(0, 3) AS s`)
	exec(`
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-scale-' || s || '-' || g.suffix, 'aws:cloud:10000000000' || s || ':us-east-1:s3', g.status, now(), now(), 'snapshot'
FROM generate_series(0, 3) AS s
CROSS JOIN (VALUES ('old', 'superseded'), ('new', 'active')) AS g(suffix, status)`)
	exec(`
UPDATE ingestion_scopes AS sc
SET active_generation_id = g.generation_id
FROM scope_generations AS g
WHERE g.scope_id = sc.scope_id AND g.status = 'active'`)
	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'f-scale-' || n,
       'aws:cloud:10000000000' || (n % 4) || ':us-east-1:s3',
       'gen-scale-' || (n % 4) || CASE WHEN ((n - 1) / 4) % 4 = 0 THEN '-old' ELSE '-new' END,
       'aws_resource', 'f-scale-' || n, '1.0.0', 'aws', 1, 'observed', 'aws', 'f-scale-' || n,
       now(), now(), false,
       jsonb_build_object(
         'resource_type', (ARRAY['aws_s3_bucket','aws_ec2_instance','aws_lambda_function','aws_rds_instance','aws_sqs_queue'])[1 + (n % 5)],
         'arn', 'arn:aws:s3:::u-scale-' || n), fact_domain_family('aws_resource')
FROM generate_series(1, $1) AS n`, ownerRows)
	exec(`
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
SELECT 'u-scale-' || n, 'order:u-scale-' || n,
       jsonb_build_object(
         'uid', 'u-scale-' || n,
         'resource_type', (ARRAY['aws_s3_bucket','aws_ec2_instance','aws_lambda_function','aws_rds_instance','aws_sqs_queue'])[1 + (n % 5)],
         'collector_kind', 'aws',
         'region', 'us-east-1',
         'account_id', '10000000000' || (n % 4),
         'arn', 'arn:aws:s3:::u-scale-' || n,
         'source_fact_id', 'f-scale-' || n,
         'management_origin', 'observed'),
       now()
FROM generate_series(1, $1) AS n`, ownerRows)
	// Dead rows rotate on a 16-row cycle independent of the 4-scope
	// cycle: the first block of four in every sixteen rows (one row per
	// scope) wins in the superseded generation, so every scope mixes
	// live and dead rows and exactly 33,000 rows are live. Filler scopes
	// with no owners keep the scope-side joins on index probes instead
	// of per-row sequential scans of four-row tables.
	exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'aws:cloud:filler-' || s || ':us-east-1:s3', 'aws_cloud', 'aws', 'aws:filler-' || s, 'aws',
       'aws:cloud:filler-' || s || ':us-east-1:s3', now(), now(), 'active', NULL
FROM generate_series(1, 2000) AS s`)
	exec(`
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-filler-' || s, 'aws:cloud:filler-' || s || ':us-east-1:s3', 'active', now(), now(), 'snapshot'
FROM generate_series(1, 2000) AS s`)
	exec(`
UPDATE ingestion_scopes AS sc
SET active_generation_id = g.generation_id
FROM scope_generations AS g
WHERE g.scope_id = sc.scope_id AND g.status = 'active' AND sc.active_generation_id IS NULL`)
	// Recompute the live total from the seeded facts instead of assuming.
	var wantLive int64
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM fact_records AS f
JOIN ingestion_scopes AS sc ON sc.scope_id = f.scope_id
WHERE f.generation_id = sc.active_generation_id`).Scan(&wantLive); err != nil {
		t.Fatalf("count live facts: %v", err)
	}
	if wantLive != liveRows {
		t.Fatalf("seeded live rows = %d, want exactly %d of %d", wantLive, liveRows, ownerRows)
	}

	backfillStart := time.Now()
	backfiller := ownerstore.CloudResourceStampBackfiller{DB: storagepostgres.SQLDB{DB: db}}
	result, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("stamp backfill at scale: %v", err)
	}
	if result.RowsStamped != ownerRows {
		t.Fatalf("stamp backfill stamped %d rows, want %d", result.RowsStamped, ownerRows)
	}
	t.Logf("scale seed: owners=%d live=%d backfill_ms=%d", ownerRows, wantLive, time.Since(backfillStart).Milliseconds())
	exec(`ANALYZE graph_node_owner`)
	exec(`ANALYZE fact_records`)
	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)

	runSummary := func(sqlText string, args []any) (map[string]int64, int64) {
		t.Helper()
		rows, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run summary: %v", err)
		}
		defer func() { _ = rows.Close() }()
		groups := map[string]int64{}
		var total int64
		for rows.Next() {
			var key string
			var count, tot int64
			if err := rows.Scan(&key, &count, &tot); err != nil {
				t.Fatalf("scan summary row: %v", err)
			}
			groups[key] = count
			total = tot
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate summary rows: %v", err)
		}
		return groups, total
	}
	median := func(samples []time.Duration) time.Duration {
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		return samples[len(samples)/2]
	}

	for _, groupBy := range []string{"account_id", "provider", "resource_type"} {
		filter := CloudResourceSummaryFilter{GroupBy: groupBy, Limit: 50, AllScopes: true}
		legacySQL, legacyArgs := buildCloudResourceSummaryQueryWithMatches(filter, cloudResourceFactMatches{})
		if !strings.HasPrefix(legacySQL, "WITH active_generations") ||
			!strings.Contains(legacySQL, "JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'") {
			t.Fatalf("%s: legacy builder no longer emits the fact-join query", groupBy)
		}
		stampedSQL, stampedArgs := buildCloudResourceSummaryStampedQueryWithMatches(filter, cloudResourceFactMatches{})

		plan := explainSummary(t, ctx, db, stampedSQL, stampedArgs)
		t.Logf("stamped plan group_by=%s:\n%s", groupBy, plan)
		if strings.Contains(plan, "fact_records") {
			t.Fatalf("%s: stamped plan touches fact_records:\n%s", groupBy, plan)
		}
		if strings.Contains(plan, "Seq Scan on ingestion_scopes") || strings.Contains(plan, "Seq Scan on scope_generations") {
			t.Fatalf("%s: stamped plan sequentially scans a scope table per row:\n%s", groupBy, plan)
		}

		// Accuracy first: identical groups and totals at scale, with the
		// total pinned to the seeded live-row count.
		legacyGroups, legacyTotal := runSummary(legacySQL, legacyArgs)
		stampedGroups, stampedTotal := runSummary(stampedSQL, stampedArgs)
		if !reflect.DeepEqual(legacyGroups, stampedGroups) || legacyTotal != stampedTotal {
			t.Fatalf("%s: legacy total %d, stamped total %d (groups equal: %v)", groupBy, legacyTotal, stampedTotal, reflect.DeepEqual(legacyGroups, stampedGroups))
		}
		if stampedTotal != wantLive {
			t.Fatalf("%s: stamped total = %d, want seeded live rows %d", groupBy, stampedTotal, wantLive)
		}

		// Warm medians from alternating A/B repeats on the same shape,
		// same database, same session cache state. The run order swaps
		// every iteration so neither builder always runs first.
		var legacySamples, stampedSamples []time.Duration
		for i := 0; i < 5; i++ {
			runLegacy := func() {
				start := time.Now()
				runSummary(legacySQL, legacyArgs)
				legacySamples = append(legacySamples, time.Since(start))
			}
			runStamped := func() {
				start := time.Now()
				runSummary(stampedSQL, stampedArgs)
				stampedSamples = append(stampedSamples, time.Since(start))
			}
			if i%2 == 0 {
				runLegacy()
				runStamped()
			} else {
				runStamped()
				runLegacy()
			}
		}
		legacyMedian, stampedMedian := median(legacySamples), median(stampedSamples)
		t.Logf("scale group_by=%s owners=%d live=%d legacy_median_ms=%d stamped_median_ms=%d",
			groupBy, ownerRows, wantLive, legacyMedian.Milliseconds(), stampedMedian.Milliseconds())
		// Scaled budget assertion: the stamped warm median must stay
		// inside the 300 ms budget at production owner cardinality.
		// The stamped path reads only the owner table and the scope
		// probes, so this budget scales with owner rows; absolute
		// production latency is still re-measured post-deploy in the
		// #12415 validation (check 6) on production hardware.
		if stampedMedian > 300*time.Millisecond {
			t.Fatalf("%s: stamped median %s exceeds the 300 ms budget at %d owners (legacy median %s on the disposable fact heap)", groupBy, stampedMedian, ownerRows, legacyMedian)
		}
	}
}

func explainSummary(t *testing.T, ctx context.Context, db *sql.DB, sqlText string, args []any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+sqlText, args...)
	if err != nil {
		t.Fatalf("explain summary: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain row: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain rows: %v", err)
	}
	return strings.Join(lines, "\n")
}
