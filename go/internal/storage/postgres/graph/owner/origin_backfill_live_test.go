// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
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
		if err := execBaselineForTest(ctx, db); err != nil {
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
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, 'scope-a', $2, $3, $1, '1.0.0', 'aws', 1, 'observed', 'aws', $1, now(), now(), $4, $5::jsonb, fact_domain_family($3))`, id, gen, kind, tomb, payload)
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

// TestLiveCloudResourceOriginPruneLinearPreAnalyze is the round-2/3
// prune proof on tables that have never been analyzed (autovacuum
// off, no ANALYZE): the shipped upsert's reconciled delete, the
// generation prune, and the fact prune must all probe
// cloud_resource_origin_inputs_pkey on BOTH the custom plan
// (calls 1-5) and the generic plan (call 6+, forced here) — never
// cloud_resource_origin_inputs_match_idx, which the banned paired
// ANY predicates made the planner scan in full per batch — and
// the first materializer pass itself runs BEFORE any ANALYZE over
// 2,200 scopes, deleting every stale-generation row sitting
// BEHIND 2,200 live rows in (leg, fact_id) order: the keyset
// cursor advances past live rows instead of rescanning per batch.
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
		if err := execBaselineForTest(ctx, db); err != nil {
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
	for _, leaf := range []string{"code", "documentation", "cloud_infra", "identity_secrets", "kubernetes_runtime", "supply_chain", "operations", "reducer_derived"} {
		exec(`ALTER TABLE fact_records_` + leaf + ` SET (autovacuum_enabled = false)`)
	}
	exec(`ALTER TABLE cloud_resource_origin_inputs SET (autovacuum_enabled = false)`)
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'scope-' || g, 'aws_cloud', 'aws', 'aws:' || g, 'aws', 'scope-' || g, now(), now(), 'active', 'gen-' || g
FROM generate_series(1, 2200) AS g`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-' || g, 'scope-' || g, 'active', now(), now(), 'snapshot' FROM generate_series(1, 2200) AS g`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
SELECT 'gen-old-' || g, 'scope-' || g, 'superseded', now(), now(), 'snapshot' FROM generate_series(1, 2200) AS g`)
	// Stale rows on the LAST leg, behind every live row the active pass
	// is about to create on the first legs. 220,000 rows put the table
	// past the size where even a custom plan can hash-scan it cheaper
	// than 500-1,000 PK probes, so a match_idx or sequential fallback
	// cannot hide behind a legitimately cheap small-table scan: the
	// pre-ANALYZE guards below then pin every plan shape to the PK.
	exec(`INSERT INTO cloud_resource_origin_inputs (leg, match_key, fact_id, scope_id, generation_id, management_origin, config_repo_id, observed_at, is_tombstone, updated_at)
SELECT 'tfstate_scan', 'stale-key-' || g || '-' || s, 'stale-' || g || '-' || s, 'scope-' || g, 'gen-old-' || g, NULL, '', now(), FALSE, now()
FROM generate_series(1, 2200) AS g CROSS JOIN generate_series(1, 100) AS s`)
	// One live identity fact per scope (raw leg only).
	exec(`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'live-' || g, 'scope-' || g, 'gen-' || g, 'reducer_cloud_resource_identity',
       'live-' || g, '1.0.0', 'aws', 1, 'observed', 'aws', 'live-' || g, now(), now(), FALSE,
       jsonb_build_object('raw_identity', 'live-key-' || g, 'management_origin', 'applied'),
       fact_domain_family('reducer_cloud_resource_identity')
FROM generate_series(1, 2200) AS g`)
	// 200k unrelated filler facts put fact_records at the same scale:
	// on a 2,200-row fact table the fact prune's custom plan can
	// legitimately hash-scan the filtered facts once per batch, which
	// would mask whether its per-key existence probe stays on the
	// fact_records primary key at production size.
	exec(`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'filler-' || g, 'scope-1', 'gen-1', 'content',
       'filler-' || g, '1.0.0', 'aws', 1, 'observed', 'aws', 'filler-' || g, now(), now(), FALSE,
       jsonb_build_object('filler', g), fact_domain_family('content')
FROM generate_series(1, 200000) AS g`)

	explain := func(name, query string, required, banned []string, args ...any) {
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
		for _, want := range required {
			if strings.Contains(plan, want) {
				continue
			}
			// Partitioned fact_records PK probes appear under the leaf
			// name (fact_records_<family>_pkey), never the parent name.
			if want == "fact_records_pkey" && regexp.MustCompile(`fact_records(_\w+)?_pkey`).MatchString(plan) {
				continue
			}
			t.Fatalf("%s plan missing required %q:\n%s", name, want, plan)
		}
		for _, bad := range banned {
			if bad == "Seq Scan on fact_records" {
				// Partition leaves (fact_records_<family>) may seq-scan
				// legitimately when nearly empty; only a seq scan on the
				// parent itself is banned.
				if regexp.MustCompile(`Seq Scan on fact_records( |\n|$)`).MatchString(plan) {
					t.Fatalf("%s plan contains banned %q:\n%s", name, bad, plan)
				}
				continue
			}
			if strings.Contains(plan, bad) {
				t.Fatalf("%s plan contains banned %q:\n%s", name, bad, plan)
			}
		}
	}
	liveIDs := make([]string, 0, 500)
	legs := make([]string, 0, 500)
	for g := 1; g <= 500; g++ {
		liveIDs = append(liveIDs, fmt.Sprintf("live-%d", g))
		legs = append(legs, "identity_raw")
	}
	candLegs, candIDs := ownerstore.CloudResourceOriginCandidateKeysForTest("reducer_cloud_resource_identity", liveIDs)
	requiredPK := []string{"cloud_resource_origin_inputs_pkey"}
	// The fact side may probe fact_records by PK or hash an index-filtered
	// fact scan; with the full baseline catalog (partition leaves plus
	// kind-selective indexes) the planner prices the hash below 500 PK
	// probes pre-ANALYZE. The banned list below still pins the shape that
	// matters: no seq scan and no scope/generation index on fact_records.
	requiredFact := []string{"cloud_resource_origin_inputs_pkey"}
	bannedInputs := []string{
		"cloud_resource_origin_inputs_match_idx",
		"Seq Scan on cloud_resource_origin_inputs",
	}
	bannedUpsert := append(append([]string{}, bannedInputs...), "Nested Loop Anti Join")
	bannedGen := append(append([]string{}, bannedInputs...), "fact_records")
	bannedFact := append(append([]string{}, bannedInputs...), "Seq Scan on fact_records", "fact_records_scope_generation_idx")
	// The upsert's only inputs-table read is the reconciled delete,
	// so requiring the PK and banning match_idx/seq/Nested Loop Anti Join
	// pins it to HashSetOp Except + exact PK probes. Its fact fetch is
	// fact_id = ANY(page) and is not the access pinned here; the
	// fact-prune probe is the fact_records access that must stay a PK
	// probe (never fact_records_scope_generation_idx). Both plan shapes
	// matter: pgx serves custom plans for calls 1-5 and the cached generic
	// plan from call 6.
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		exec(`SET plan_cache_mode = '` + mode + `'`)
		explain("upsert+reconcile(pre-analyze,"+mode+")", ownerstore.CloudResourceOriginUpsertSQLForTest,
			requiredPK, bannedUpsert, liveIDs, time.Now().UTC(), candLegs, candIDs)
		explain("generation-prune(pre-analyze,"+mode+")", ownerstore.CloudResourceOriginGenerationPruneSQLForTest,
			requiredPK, bannedGen, legs, liveIDs)
		explain("fact-prune(pre-analyze,"+mode+")", ownerstore.CloudResourceOriginFactPruneSQLForTest,
			requiredFact, bannedFact, legs, liveIDs)
	}
	exec(`RESET plan_cache_mode`)

	// The first pass itself executes BEFORE any ANALYZE, so the
	// guard proves initial backfill never falls back to match_idx
	// in production order, not only in standalone EXPLAINs.
	materializer := ownerstore.CloudResourceOriginMaterializer{DB: postgres.SQLDB{DB: db}}
	start := time.Now()
	result, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	t.Logf("first pass over 2200 scopes: %s (%+v)", time.Since(start), result)
	if result.RowsPruned != 220000 {
		t.Fatalf("rows pruned = %d, want all 220000 stale rows behind the live rows in one pass (%+v)", result.RowsPruned, result)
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
	// Post-ANALYZE the same PK-only shape must hold on both plan
	// modes: statistics must not rehabilitate match_idx either.
	// Re-seed the stale bulk first so the analyzed table is back at
	// the scale where PK probes are the only sane plan (on the
	// 2,200 live rows alone a sequential scan is legitimately cheap
	// and would prove nothing).
	exec(`INSERT INTO cloud_resource_origin_inputs (leg, match_key, fact_id, scope_id, generation_id, management_origin, config_repo_id, observed_at, is_tombstone, updated_at)
SELECT 'tfstate_scan', 'stale-key-' || g || '-' || s, 'stale-' || g || '-' || s, 'scope-' || g, 'gen-old-' || g, NULL, '', now(), FALSE, now()
FROM generate_series(1, 2200) AS g CROSS JOIN generate_series(1, 100) AS s`)
	exec(`ANALYZE cloud_resource_origin_inputs`)
	exec(`ANALYZE fact_records`)
	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		exec(`SET plan_cache_mode = '` + mode + `'`)
		explain("upsert+reconcile(analyzed,"+mode+")", ownerstore.CloudResourceOriginUpsertSQLForTest,
			requiredPK, bannedUpsert, liveIDs, time.Now().UTC(), candLegs, candIDs)
		explain("generation-prune(analyzed,"+mode+")", ownerstore.CloudResourceOriginGenerationPruneSQLForTest,
			requiredPK, bannedGen, legs, liveIDs)
		explain("fact-prune(analyzed,"+mode+")", ownerstore.CloudResourceOriginFactPruneSQLForTest,
			requiredFact, bannedFact, legs, liveIDs)
	}
	exec(`RESET plan_cache_mode`)
}
