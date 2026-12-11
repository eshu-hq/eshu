// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestLiveCloudResourceOriginMaterializer is the live Postgres proof for
// the #12444 materializer: active-generation identity/tfstate facts expand
// into the five legs with normalized keys, superseded/tombstone/mode=data
// facts are carried or excluded per leg contract, a re-run is a no-op,
// and superseding a generation prunes its rows on repair.
func TestLiveCloudResourceOriginMaterializer(t *testing.T) {
	if os.Getenv("ESHU_GRAPH_NODE_OWNER_BACKFILL_LIVE") != "1" {
		t.Skip("set ESHU_GRAPH_NODE_OWNER_BACKFILL_LIVE=1 to run the live Postgres proof")
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("ESHU_POSTGRES_DSN is required")
	}
	ctx := t.Context()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	schema := fmt.Sprintf("eshu_origin_inputs_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set isolated search path: %v", err)
	}
	for _, definition := range []string{
		"ingestion_scopes", "scope_generations", "fact_records",
		"graph_node_owner_backfill_state", "cloud_resource_origin_inputs",
		"cloud_resource_origin_inputs_match_idx", "cloud_resource_origin_inputs_managed_idx",
	} {
		if _, err := db.ExecContext(ctx, postgres.MigrationSQL(definition)); err != nil {
			t.Fatalf("apply %s migration: %v", definition, err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.60q: %v", query, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('scope-a', 'aws_cloud', 'aws', 'aws:1', 'aws', 'scope-a', now(), now(), 'active', NULL)`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ('gen-a', 'scope-a', 'active', now(), now(), 'snapshot'), ('gen-a-old', 'scope-a', 'superseded', now(), now(), 'snapshot'), ('gen-b', 'scope-a', 'pending', now(), now(), 'snapshot')`)
	exec(`UPDATE ingestion_scopes SET active_generation_id = 'gen-a' WHERE scope_id = 'scope-a'`)
	fact := func(id, gen, kind string, tomb bool, payload string) {
		exec(`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, 'scope-a', $2, $3, $1, '1.0.0', 'aws', 1, 'observed', 'aws', $1, now(), now(), $4, $5::jsonb)`, id, gen, kind, tomb, payload)
	}
	fact("id-1", "gen-a", "reducer_cloud_resource_identity", false,
		`{"cloud_resource_uid":"u-1","raw_identity":"/SUBSCRIPTIONS/X/y","management_origin":"applied"}`)
	fact("id-old", "gen-a-old", "reducer_cloud_resource_identity", false,
		`{"cloud_resource_uid":"u-old","management_origin":"applied"}`)
	fact("id-tomb", "gen-a", "reducer_cloud_resource_identity", true,
		`{"cloud_resource_uid":"u-tomb","management_origin":"declared"}`)
	fact("tf-1", "gen-a", "terraform_state_resource", false,
		`{"mode":"managed","repo_id":"repository:fallback","attributes":{"self_link":"https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/i"}}`)
	fact("tf-data", "gen-a", "terraform_state_resource", false,
		`{"mode":"data","attributes":{"arn":"arn:aws:s3:::data"}}`)

	materializer := ownerstore.CloudResourceOriginMaterializer{DB: postgres.SQLDB{DB: db}}
	result, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	// id-1: 2 legs; id-tomb: 1 leg (tombstone carried); tf-1: scan+mc = 2.
	if result.RowsUpserted != 5 {
		t.Fatalf("rows upserted = %d, want 5 (%+v)", result.RowsUpserted, result)
	}
	var azureKey, gcpKey, configRepo string
	var tomb bool
	if err := db.QueryRowContext(ctx, `SELECT match_key FROM cloud_resource_origin_inputs WHERE leg='identity_raw'`).Scan(&azureKey); err != nil {
		t.Fatalf("read identity_raw: %v", err)
	}
	if azureKey != "/subscriptions/x/y" {
		t.Fatalf("identity_raw match_key = %q, want Azure case-folded", azureKey)
	}
	if err := db.QueryRowContext(ctx, `SELECT match_key, config_repo_id FROM cloud_resource_origin_inputs WHERE leg='tfstate_scan'`).Scan(&gcpKey, &configRepo); err != nil {
		t.Fatalf("read tfstate_scan: %v", err)
	}
	if gcpKey != "//compute.googleapis.com/projects/p/zones/z/instances/i" || configRepo != "repository:fallback" {
		t.Fatalf("tfstate_scan = %q config %q, want GCP normalized key and repo_id fallback", gcpKey, configRepo)
	}
	if err := db.QueryRowContext(ctx, `SELECT is_tombstone FROM cloud_resource_origin_inputs WHERE fact_id='id-tomb'`).Scan(&tomb); err != nil || !tomb {
		t.Fatalf("tombstone leg = %v, %v; want carried true", tomb, err)
	}
	complete, err := ownerstore.CloudResourceOriginInputsComplete(ctx, postgres.SQLDB{DB: db})
	if err != nil || !complete {
		t.Fatalf("marker = %v, %v; want true", complete, err)
	}
	again, err := materializer.Run(ctx)
	if err != nil || again.RowsUpserted != 0 || again.RowsPruned != 0 {
		t.Fatalf("re-run = %+v, %v; want no-op", again, err)
	}
	// In-place narrowing: give tf-1 an arn leg, then blank raw_identity,
	// drop attributes.arn, and blank a management_origin in place. The
	// same-statement reconcile must delete every orphaned leg.
	exec(`UPDATE graph_node_owner_backfill_state SET completed_at = now() - interval '1 day' WHERE backfill_key = $1`, ownerstore.CloudResourceOriginInputsKey)
	exec(`UPDATE fact_records SET payload = '{"mode":"managed","repo_id":"repository:fallback","attributes":{"self_link":"https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/i","arn":"arn:aws:s3:::tf-1"}}'::jsonb WHERE fact_id = 'tf-1'`)
	if _, err := materializer.Run(ctx); err != nil {
		t.Fatalf("materialize after arn add: %v", err)
	}
	var arnLegs int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cloud_resource_origin_inputs WHERE leg = 'tfstate_arn'`).Scan(&arnLegs); err != nil || arnLegs != 1 {
		t.Fatalf("tfstate_arn legs = %d, %v; want 1 after arn add", arnLegs, err)
	}
	exec(`UPDATE fact_records SET payload = '{"cloud_resource_uid":"u-1","raw_identity":"","management_origin":"applied"}'::jsonb WHERE fact_id = 'id-1'`)
	exec(`UPDATE fact_records SET payload = '{"mode":"managed","repo_id":"repository:fallback","attributes":{"self_link":"https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/i"}}'::jsonb WHERE fact_id = 'tf-1'`)
	exec(`UPDATE fact_records SET payload = '{"cloud_resource_uid":"u-tomb","management_origin":""}'::jsonb WHERE fact_id = 'id-tomb'`)
	narrowed, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("materialize after narrowing: %v", err)
	}
	if narrowed.RowsPruned < 3 {
		t.Fatalf("narrowing run pruned %d rows, want >= 3 reconciled orphans (%+v)", narrowed.RowsPruned, narrowed)
	}
	legsOf := func(factID string) []string {
		t.Helper()
		rs, err := db.QueryContext(ctx, `SELECT leg FROM cloud_resource_origin_inputs WHERE fact_id = $1 ORDER BY leg`, factID)
		if err != nil {
			t.Fatalf("legs of %s: %v", factID, err)
		}
		defer func() { _ = rs.Close() }()
		var legs []string
		for rs.Next() {
			var leg string
			if err := rs.Scan(&leg); err != nil {
				t.Fatalf("scan leg: %v", err)
			}
			legs = append(legs, leg)
		}
		return legs
	}
	if got := legsOf("id-1"); len(got) != 1 || got[0] != "identity_uid" {
		t.Fatalf("id-1 legs after raw blank = %v, want [identity_uid]", got)
	}
	if got := legsOf("tf-1"); len(got) != 2 {
		t.Fatalf("tf-1 legs after arn drop = %v, want scan+mc only", got)
	}
	if got := legsOf("id-tomb"); len(got) != 0 {
		t.Fatalf("id-tomb legs after origin blank = %v, want none", got)
	}
	var markerAgeSeconds float64
	if err := db.QueryRowContext(ctx, `SELECT extract(epoch FROM now() - completed_at) FROM graph_node_owner_backfill_state WHERE backfill_key = $1`, ownerstore.CloudResourceOriginInputsKey).Scan(&markerAgeSeconds); err != nil {
		t.Fatalf("read marker freshness: %v", err)
	}
	if markerAgeSeconds > 60 {
		t.Fatalf("marker completed_at age = %.0fs, want refreshed by the repair pass", markerAgeSeconds)
	}
	// Supersede gen-a: repair prunes every remaining leg (3 after narrowing).
	exec(`UPDATE scope_generations SET status='superseded' WHERE generation_id='gen-a'`)
	exec(`UPDATE scope_generations SET status='active' WHERE generation_id='gen-b'`)
	exec(`UPDATE ingestion_scopes SET active_generation_id='gen-b' WHERE scope_id='scope-a'`)
	repair, err := materializer.Run(ctx)
	if err != nil || repair.RowsPruned != 3 {
		t.Fatalf("repair = %+v, %v; want 3 pruned", repair, err)
	}
}

// TestLiveCloudResourceOriginPruneLinearPreAnalyze is the round-2
// prune proof on tables that have never been analyzed (autovacuum
// off, no ANALYZE): the shipped upsert, generation-prune, and
// fact-prune statements must plan without any sequential scan of
// cloud_resource_origin_inputs or fact_records, and one materializer
// pass over 2,200 scopes must delete every stale-generation row
// sitting BEHIND 2,200 live rows in (leg, fact_id) order — the
// keyset cursor advances past live rows instead of rescanning them
// per delete batch.
func TestLiveCloudResourceOriginPruneLinearPreAnalyze(t *testing.T) {
	if os.Getenv("ESHU_GRAPH_NODE_OWNER_BACKFILL_LIVE") != "1" {
		t.Skip("set ESHU_GRAPH_NODE_OWNER_BACKFILL_LIVE=1 to run the live Postgres proof")
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("ESHU_POSTGRES_DSN is required")
	}
	ctx := t.Context()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	schema := fmt.Sprintf("eshu_origin_prune_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set isolated search path: %v", err)
	}
	for _, definition := range []string{
		"ingestion_scopes", "scope_generations", "fact_records",
		"graph_node_owner_backfill_state", "cloud_resource_origin_inputs",
		"cloud_resource_origin_inputs_match_idx", "cloud_resource_origin_inputs_managed_idx",
	} {
		if _, err := db.ExecContext(ctx, postgres.MigrationSQL(definition)); err != nil {
			t.Fatalf("apply %s migration: %v", definition, err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.60q: %v", query, err)
		}
	}
	// Pre-ANALYZE forever: no autoanalyze may rescue a bad plan.
	exec(`ALTER TABLE fact_records SET (autovacuum_enabled = false)`)
	exec(`ALTER TABLE cloud_resource_origin_inputs SET (autovacuum_enabled = false)`)
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'scope-' || g, 'aws_cloud', 'aws', 'aws:' || g, 'aws', 'scope-' || g, now(), now(), 'active', 'gen-' || g
FROM generate_series(1, 2200) AS g`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-' || g, 'scope-' || g, 'active', now(), now(), 'snapshot' FROM generate_series(1, 2200) AS g`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-old-' || g, 'scope-' || g, 'superseded', now(), now(), 'snapshot' FROM generate_series(1, 2200) AS g`)
	// Stale rows on the LAST leg, behind every live row the active pass
	// is about to create on the first legs. 22,000 rows put the table
	// at the size where a per-batch sequential scan is the quadratic
	// shape the pre-ANALYZE plan guards below exist to exclude.
	exec(`INSERT INTO cloud_resource_origin_inputs (leg, match_key, fact_id, scope_id, generation_id, management_origin, config_repo_id, observed_at, is_tombstone, updated_at)
SELECT 'tfstate_scan', 'stale-key-' || g || '-' || s, 'stale-' || g || '-' || s, 'scope-' || g, 'gen-old-' || g, NULL, '', now(), FALSE, now()
FROM generate_series(1, 2200) AS g CROSS JOIN generate_series(1, 10) AS s`)
	// One live identity fact per scope (raw leg only).
	exec(`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'live-' || g, 'scope-' || g, 'gen-' || g, 'reducer_cloud_resource_identity',
       'live-' || g, '1.0.0', 'aws', 1, 'observed', 'aws', 'live-' || g, now(), now(), FALSE,
       jsonb_build_object('raw_identity', 'live-key-' || g, 'management_origin', 'applied')
FROM generate_series(1, 2200) AS g`)

	explain := func(name, query string, banned []string, args ...any) {
		t.Helper()
		rs, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
		if err != nil {
			t.Fatalf("%s explain: %v", name, err)
		}
		defer func() { _ = rs.Close() }()
		var lines []string
		for rs.Next() {
			var line string
			if err := rs.Scan(&line); err != nil {
				t.Fatalf("%s explain scan: %v", name, err)
			}
			lines = append(lines, line)
		}
		plan := strings.Join(lines, "\n")
		for _, bad := range banned {
			if strings.Contains(plan, bad) {
				t.Fatalf("%s pre-ANALYZE plan contains %q:\n%s", name, bad, plan)
			}
		}
	}
	liveIDs := make([]string, 0, 500)
	legs := make([]string, 0, 500)
	for g := 1; g <= 500; g++ {
		liveIDs = append(liveIDs, fmt.Sprintf("live-%d", g))
		legs = append(legs, "identity_raw")
	}
	// The upsert's only inputs-table read is the reconciled delete, so
	// banning inputs seq scans pins it to the (leg, fact_id) PK. Its
	// fact fetch is fact_id = ANY(page) and may seq-scan a 2,200-row
	// unanalyzed table the planner believes is empty; the fact-prune
	// probe below is the fact_records access that must stay a PK probe.
	explain("upsert+reconcile", ownerstore.CloudResourceOriginUpsertSQLForTest,
		[]string{"Seq Scan on cloud_resource_origin_inputs"}, liveIDs, time.Now().UTC())
	explain("generation-prune", ownerstore.CloudResourceOriginGenerationPruneSQLForTest,
		[]string{"Seq Scan on cloud_resource_origin_inputs", "fact_records"}, legs, liveIDs)
	// The fact prune runs as a prepared statement in production, so
	// its steady-state shape is the generic plan: unknown unnest
	// cardinality makes the planner probe both primary keys per key
	// instead of hashing a custom-plan array literal.
	exec(`SET plan_cache_mode = 'force_generic_plan'`)
	explain("fact-prune", ownerstore.CloudResourceOriginFactPruneSQLForTest,
		[]string{"Seq Scan on cloud_resource_origin_inputs", "Seq Scan on fact_records"}, legs, liveIDs)
	exec(`RESET plan_cache_mode`)
	// With production-like statistics at pre-prune size, the
	// generation prune must page and delete strictly on indexes.
	exec(`ANALYZE cloud_resource_origin_inputs`)
	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)
	explain("generation-prune(analyzed)", ownerstore.CloudResourceOriginGenerationPruneSQLForTest,
		[]string{"Seq Scan on cloud_resource_origin_inputs", "fact_records"}, legs, liveIDs)

	materializer := ownerstore.CloudResourceOriginMaterializer{DB: postgres.SQLDB{DB: db}}
	start := time.Now()
	result, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	t.Logf("first pass over 2200 scopes: %s (%+v)", time.Since(start), result)
	if result.RowsPruned != 22000 {
		t.Fatalf("rows pruned = %d, want all 22000 stale rows behind the live rows in one pass (%+v)", result.RowsPruned, result)
	}
	var remaining, stale int64
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE fact_id LIKE 'stale-%') FROM cloud_resource_origin_inputs`).Scan(&remaining, &stale); err != nil {
		t.Fatalf("count remaining inputs: %v", err)
	}
	if remaining != 2200 || stale != 0 {
		t.Fatalf("remaining inputs = %d (stale %d), want 2200 live and 0 stale", remaining, stale)
	}
	again, err := materializer.Run(ctx)
	if err != nil || again.RowsPruned != 0 || again.RowsUpserted != 0 {
		t.Fatalf("steady-state re-run = %+v, %v; want no-op (linear pass, nothing rescanned into deletes)", again, err)
	}
}
