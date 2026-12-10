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
	// Supersede gen-a: repair prunes every leg.
	exec(`UPDATE scope_generations SET status='superseded' WHERE generation_id='gen-a'`)
	exec(`UPDATE scope_generations SET status='active' WHERE generation_id='gen-b'`)
	exec(`UPDATE ingestion_scopes SET active_generation_id='gen-b' WHERE scope_id='scope-a'`)
	repair, err := materializer.Run(ctx)
	if err != nil || repair.RowsPruned != 5 {
		t.Fatalf("repair = %+v, %v; want 5 pruned", repair, err)
	}
}
