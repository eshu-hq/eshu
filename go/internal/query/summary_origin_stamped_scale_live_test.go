// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"sort"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceOriginStampedScaleLive is the #12444 scaled guard: at
// production owner cardinality (44,000 owners, 33,000 live, mirroring
// summary_stamped_scale_live_test.go) with parity-cardinality materialized
// origin inputs, the fully stamped group_by=management_origin and
// management_origin=applied builders must (a) return the seed-formula groups
// (legacy equality is the differential test's job), (b) plan with no fact_records node and per-owner
// (leg, match_key) index probes (one candidate-enumeration scan is
// allowed on the applied shape), and (c) keep warm medians inside 300 ms.
func TestCloudResourceOriginStampedScaleLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	const ownerRows = 44000
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.80q: %v", query, err)
		}
	}
	exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'aws:cloud:20000000000' || s || ':us-east-1:s3', 'aws_cloud', 'aws', 'aws:20000000000' || s, 'aws',
       'aws:cloud:20000000000' || s || ':us-east-1:s3', now(), now(), 'active', NULL
FROM generate_series(0, 3) AS s`)
	exec(`
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-origin-' || s || '-' || g.suffix, 'aws:cloud:20000000000' || s || ':us-east-1:s3', g.status, now(), now(), 'snapshot'
FROM generate_series(0, 3) AS s
CROSS JOIN (VALUES ('old', 'superseded'), ('new', 'active')) AS g(suffix, status)`)
	exec(`
UPDATE ingestion_scopes AS sc SET active_generation_id = g.generation_id
FROM scope_generations AS g
WHERE g.scope_id = sc.scope_id AND g.status = 'active'`)
	// 2,196 filler scopes (2,200 total) so scope/generation joins plan
	// as probes at production scope cardinality, mirroring
	// summary_stamped_scale_live_test.go.
	exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'aws:cloud:filler-' || s || ':us-east-1:s3', 'aws_cloud', 'aws', 'aws:filler-' || s, 'aws',
       'aws:cloud:filler-' || s || ':us-east-1:s3', now(), now(), 'active', NULL
FROM generate_series(0, 2195) AS s`)
	exec(`
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-filler-' || s, 'aws:cloud:filler-' || s || ':us-east-1:s3', 'active', now(), now(), 'snapshot'
FROM generate_series(0, 2195) AS s`)
	exec(`
UPDATE ingestion_scopes AS sc SET active_generation_id = g.generation_id
FROM scope_generations AS g
WHERE g.scope_id = sc.scope_id AND g.status = 'active' AND sc.scope_id LIKE 'aws:cloud:filler-%'`)
	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'f-origin-' || n,
       'aws:cloud:20000000000' || (n % 4) || ':us-east-1:s3',
       'gen-origin-' || (n % 4) || CASE WHEN ((n - 1) / 4) % 4 = 0 THEN '-old' ELSE '-new' END,
       'aws_resource', 'f-origin-' || n, '1.0.0', 'aws', 1, 'observed', 'aws', 'f-origin-' || n,
       now(), now(), false,
       jsonb_build_object('resource_type', 'aws_s3_bucket', 'arn', 'arn:aws:s3:::u-origin-' || n)
FROM generate_series(1, $1) AS n`, ownerRows)
	exec(`
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
SELECT 'u-origin-' || n, 'order:u-origin-' || n,
       jsonb_build_object(
         'uid', 'u-origin-' || n, 'resource_type', 'aws_s3_bucket', 'collector_kind', 'aws',
         'region', 'us-east-1', 'account_id', '20000000000' || (n % 4),
         'arn', 'arn:aws:s3:::u-origin-' || n, 'source_fact_id', 'f-origin-' || n,
         'management_origin', 'observed'),
       now()
FROM generate_series(1, $1) AS n`, ownerRows)
	// Identity facts for live rows only, with realistic observed-heavy
	// skew: applied for n%20 in (0,1,2), declared for n%20 in (3,4),
	// none otherwise (75% of live owners stay observed). Every identity
	// fact also carries raw_identity so both identity legs materialize.
	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'id-origin-' || n,
       'aws:cloud:20000000000' || (n % 4) || ':us-east-1:s3',
       'gen-origin-' || (n % 4) || '-new',
       'reducer_cloud_resource_identity', 'id-origin-' || n, '1.0.0', 'aws', 1, 'observed', 'aws', 'id-origin-' || n,
       now(), now(), false,
       jsonb_build_object(
         'cloud_resource_uid', 'u-origin-' || n,
         'raw_identity', 'arn:aws:s3:::u-origin-' || n,
         'management_origin', CASE WHEN n % 20 IN (0, 1, 2) THEN 'applied' ELSE 'declared' END)
FROM generate_series(1, $1) AS n
WHERE ((n - 1) / 4) % 4 <> 0 AND n % 20 IN (0, 1, 2, 3, 4)`, ownerRows)
	// Tfstate facts for already-applied live owners only (so the group
	// formula below is unchanged): n%20=0 carries the owner ARN
	// (tfstate_scan + tfstate_arn legs), n%20=1 carries a GCP self_link
	// (tfstate_scan + tfstate_mc legs, unmatched by any AWS owner).
	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'tf-origin-' || n,
       'aws:cloud:20000000000' || (n % 4) || ':us-east-1:s3',
       'gen-origin-' || (n % 4) || '-new',
       'terraform_state_resource', 'tf-origin-' || n, '1.0.0', 'aws', 1, 'observed', 'aws', 'tf-origin-' || n,
       now(), now(), false,
       CASE WHEN n % 20 = 0 THEN
         jsonb_build_object('mode', 'managed', 'attributes', jsonb_build_object('arn', 'arn:aws:s3:::u-origin-' || n))
       ELSE
         jsonb_build_object('mode', 'managed', 'attributes', jsonb_build_object('self_link', 'https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/i-' || n))
       END
FROM generate_series(1, $1) AS n
WHERE ((n - 1) / 4) % 4 <> 0 AND n % 20 IN (0, 1)`, ownerRows)
	exec(`ANALYZE fact_records`)
	exec(`ANALYZE graph_node_owner`)

	if _, err := (ownerstore.CloudResourceStampBackfiller{DB: storagepostgres.SQLDB{DB: db}}).Run(ctx); err != nil {
		t.Fatalf("stamp backfill: %v", err)
	}
	mat, err := (ownerstore.CloudResourceOriginMaterializer{DB: storagepostgres.SQLDB{DB: db}}).Run(ctx)
	if err != nil {
		t.Fatalf("origin materialize: %v", err)
	}
	// VACUUM so the covering match index can serve true Index Only
	// Scans (visibility map set), as on a vacuumed production table.
	exec(`VACUUM (ANALYZE) cloud_resource_origin_inputs`)
	exec(`VACUUM (ANALYZE) graph_node_owner`)
	exec(`VACUUM (ANALYZE) ingestion_scopes`)
	exec(`VACUUM (ANALYZE) scope_generations`)
	var inputRows int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cloud_resource_origin_inputs`).Scan(&inputRows); err != nil {
		t.Fatalf("count inputs: %v", err)
	}
	t.Logf("materialized origin inputs: rows_upserted=%d table_rows=%d pages=%d", mat.RowsUpserted, inputRows, mat.Pages)
	if inputRows < 20000 {
		t.Fatalf("origin inputs = %d, want parity cardinality >= 20000", inputRows)
	}

	runGroups := func(sqlText string, args []any) map[string]int64 {
		t.Helper()
		rs, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run summary: %v", err)
		}
		defer func() { _ = rs.Close() }()
		groups := map[string]int64{}
		for rs.Next() {
			var key string
			var count, total int64
			if err := rs.Scan(&key, &count, &total); err != nil {
				t.Fatalf("scan summary: %v", err)
			}
			groups[key] = count
		}
		if err := rs.Err(); err != nil {
			t.Fatalf("iterate summary: %v", err)
		}
		return groups
	}
	explain := func(sqlText string, args []any) string {
		t.Helper()
		rs, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sqlText, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		defer func() { _ = rs.Close() }()
		var lines []string
		for rs.Next() {
			var line string
			if err := rs.Scan(&line); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	median := func(durations []time.Duration) time.Duration {
		sorted := append([]time.Duration(nil), durations...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		return sorted[len(sorted)/2]
	}

	// list(management_origin=observed, Limit=51) must keep the owner
	// page index order through the LIMIT 1 liveness lateral and
	// early-stop: no sequential owner scan, no fact_records, exact page.
	for _, tc := range []struct {
		name   string
		filter CloudResourceListPageFilter
	}{
		{"list_observed_all", CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 51, AllScopes: true}},
		{"list_observed_scoped", CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 51, AllowedScopeIDs: []string{"aws:cloud:200000000000:us-east-1:s3", "aws:cloud:200000000001:us-east-1:s3", "aws:cloud:200000000002:us-east-1:s3", "aws:cloud:200000000003:us-east-1:s3"}}},
	} {
		listSQL, listArgs := buildCloudResourceOriginListQuery(tc.filter, cloudResourceFactMatches{}, true, true)
		if strings.Contains(listSQL, "fact_records") {
			t.Fatalf("%s: stamped list SQL reads fact_records", tc.name)
		}
		plan := explain(listSQL, listArgs)
		t.Logf("%s stamped plan:\n%s", tc.name, plan)
		if !strings.Contains(plan, "graph_node_owner_cloud_resource_page_idx") {
			t.Fatalf("%s: plan does not early-stop on the owner page index:\n%s", tc.name, plan)
		}
		for _, bad := range []string{"Seq Scan on graph_node_owner", "fact_records", "Seq Scan on ingestion_scopes", "Seq Scan on scope_generations"} {
			if strings.Contains(plan, bad) {
				t.Fatalf("%s: plan contains %q:\n%s", tc.name, bad, plan)
			}
		}
		rs, err := db.QueryContext(ctx, listSQL, listArgs...)
		if err != nil {
			t.Fatalf("%s: run list: %v", tc.name, err)
		}
		count := 0
		for rs.Next() {
			var uid, resourceType string
			if err := rs.Scan(&uid, &resourceType); err != nil {
				t.Fatalf("%s: scan list: %v", tc.name, err)
			}
			count++
		}
		_ = rs.Close()
		if count != 51 {
			t.Fatalf("%s: returned %d rows, want the full 51-row page", tc.name, count)
		}
	}

	for _, tc := range []struct {
		name   string
		filter CloudResourceSummaryFilter
	}{
		{"group_by_management_origin", CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 50, AllScopes: true}},
		{"management_origin_applied", CloudResourceSummaryFilter{GroupBy: "resource_type", ManagementOrigin: "applied", Limit: 50, AllScopes: true}},
	} {
		stampedSQL, stampedArgs := buildCloudResourceSummaryOriginStampedQueryWithMatches(tc.filter, cloudResourceFactMatches{})
		if strings.Contains(stampedSQL, "fact_records") {
			t.Fatalf("%s: stamped SQL reads fact_records", tc.name)
		}
		// Legacy-vs-stamped equality is proven by the differential live
		// test; at this cardinality the legacy origin builders are the
		// known-slow path this issue removes, so the scale guard asserts
		// the stamped groups against the seed formula instead: 33,000
		// live owners, observed-heavy (applied n%20 in (0,1,2), declared
		// n%20 in (3,4), observed otherwise; tfstate legs only ever
		// reinforce already-applied owners).
		want := map[string]int64{}
		for n := 1; n <= ownerRows; n++ {
			if ((n-1)/4)%4 == 0 {
				continue
			}
			switch n % 20 {
			case 0, 1, 2:
				want["applied"]++
			case 3, 4:
				want["declared"]++
			default:
				want["observed"]++
			}
		}
		stampedGroups := runGroups(stampedSQL, stampedArgs)
		if tc.name == "group_by_management_origin" {
			if len(stampedGroups) != len(want) {
				t.Fatalf("%s: stamped groups %v, want %v", tc.name, stampedGroups, want)
			}
			for k, v := range want {
				if stampedGroups[k] != v {
					t.Fatalf("%s: group %s stamped %d, want %d (all %v)", tc.name, k, stampedGroups[k], v, stampedGroups)
				}
			}
		} else if stampedGroups["aws_s3_bucket"] != want["applied"] {
			t.Fatalf("%s: stamped groups %v, want aws_s3_bucket=%d", tc.name, stampedGroups, want["applied"])
		}
		plan := explain(stampedSQL, stampedArgs)
		t.Logf("%s stamped plan:\n%s", tc.name, plan)
		if strings.Contains(plan, "fact_records") {
			t.Fatalf("%s: stamped plan touches fact_records:\n%s", tc.name, plan)
		}
		// Per-owner origin probes must be index scans. The applied
		// shape's candidate CTE enumerates every applied input once to
		// seed candidate_owners; at this fixture's 50% applied
		// selectivity a single sequential pass over the narrow inputs
		// table (loops=1, ~3ms) is the cheapest enumeration, so exactly
		// one such scan is allowed there and none on the group path.
		seqScans := strings.Count(plan, "Seq Scan on cloud_resource_origin_inputs")
		if seqScans > 1 || (tc.name == "group_by_management_origin" && seqScans != 0) {
			t.Fatalf("%s: stamped plan has %d sequential scans of origin inputs, want per-owner index probes:\n%s", tc.name, seqScans, plan)
		}
		if tc.name == "group_by_management_origin" {
			// #12517: one pass over the owner ledger. Reading it a second
			// time for liveness and joining back on uid spilled and cost
			// one scope probe per live owner.
			if got := strings.Count(plan, " on graph_node_owner"); got != 1 {
				t.Fatalf("%s: stamped plan reads graph_node_owner %d times, want once:\n%s", tc.name, got, plan)
			}
			if !strings.Contains(plan, "cloud_resource_origin_inputs_match_idx") {
				t.Fatalf("%s: per-owner probes do not use the covering match index:\n%s", tc.name, plan)
			}
			if strings.Contains(plan, "cloud_resource_origin_inputs_pkey") {
				t.Fatalf("%s: per-owner probes fall back to the primary key:\n%s", tc.name, plan)
			}
			// One-time sequential scans that build a hash side over
			// the 2,200-row scope tables are optimal; a repeated
			// per-owner scan is the banned shape.
			for _, line := range strings.Split(plan, "\n") {
				if (strings.Contains(line, "Seq Scan on ingestion_scopes") || strings.Contains(line, "Seq Scan on scope_generations")) && !strings.Contains(line, "loops=1)") {
					t.Fatalf("%s: stamped plan rescans a scope table per row: %s\n%s", tc.name, line, plan)
				}
			}
		}
		var durations []time.Duration
		for i := 0; i < 5; i++ {
			start := time.Now()
			_ = runGroups(stampedSQL, stampedArgs)
			durations = append(durations, time.Since(start))
		}
		med := median(durations)
		t.Logf("%s stamped warm median: %s (runs %v) groups %v", tc.name, med, durations, stampedGroups)
		if med > 300*time.Millisecond {
			t.Fatalf("%s: stamped warm median %s exceeds 300ms budget", tc.name, med)
		}
	}
}
