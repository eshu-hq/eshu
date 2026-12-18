// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestLiveGraphNodeOwnerBackfillPreservesRealOwnersAndScales(t *testing.T) {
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
	schema := fmt.Sprintf("eshu_owner_backfill_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set isolated search path: %v", err)
	}
	for _, definition := range []string{"graph_node_owner", "graph_node_owner_backfill_state"} {
		if _, err := db.ExecContext(ctx, postgres.MigrationSQL(definition)); err != nil {
			t.Fatalf("apply %s migration: %v", definition, err)
		}
	}

	realKey := "2026-07-21T18:00:00.000000000Z|fact-real"
	realRow := `{"uid":"uid-race","resource_type":"aws_s3_bucket","source_fact_id":"fact-real"}`
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, $2, $3, now())`, "uid-race", realKey, []byte(realRow)); err != nil {
		t.Fatalf("seed real reducer owner: %v", err)
	}

	const rowCount = 20000
	entries := make([]ownerstore.GraphNodeOwnerEntry, 0, rowCount)
	for index := 0; index < rowCount; index++ {
		uid := fmt.Sprintf("uid-%05d", index)
		factID := fmt.Sprintf("fact-%05d", index)
		row, err := json.Marshal(map[string]any{
			"uid":            uid,
			"resource_type":  "aws_s3_bucket",
			"source_fact_id": factID,
		})
		if err != nil {
			t.Fatalf("marshal row %d: %v", index, err)
		}
		entries = append(entries, ownerstore.GraphNodeOwnerEntry{
			UID:            uid,
			SourceOrderKey: ownerstore.GraphNodeOwnerBackfillMinimumOrderKeyPrefix + factID,
			WinningRow:     row,
		})
	}
	entries = append(entries, ownerstore.GraphNodeOwnerEntry{
		UID:            "uid-race",
		SourceOrderKey: ownerstore.GraphNodeOwnerBackfillMinimumOrderKeyPrefix + "fact-old",
		WinningRow:     json.RawMessage(`{"uid":"uid-race","resource_type":"aws_s3_bucket","source_fact_id":"fact-old"}`),
	})

	store := ownerstore.NewGraphNodeOwnerBackfillStore(postgres.SQLDB{DB: db})
	started := time.Now()
	if err := store.SeedExistingGraphNodeOwners(ctx, entries, started.UTC()); err != nil {
		t.Fatalf("seed %d existing owners: %v", rowCount, err)
	}
	duration := time.Since(started)
	t.Logf("seeded %d existing graph owners in %s", rowCount, duration)

	var gotKey, gotFactID string
	if err := db.QueryRowContext(ctx, `
SELECT source_order_key, winning_row->>'source_fact_id'
FROM graph_node_owner
WHERE uid = 'uid-race'`).Scan(&gotKey, &gotFactID); err != nil {
		t.Fatalf("read race owner: %v", err)
	}
	if gotKey != realKey || gotFactID != "fact-real" {
		t.Fatalf("minimum-key backfill displaced real owner: key=%q fact=%q", gotKey, gotFactID)
	}

	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM graph_node_owner").Scan(&count); err != nil {
		t.Fatalf("count seeded owners: %v", err)
	}
	if got, want := count, rowCount+1; got != want {
		t.Fatalf("owner count = %d, want %d", got, want)
	}
	if err := store.MarkCloudResourceBackfillComplete(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("mark completion: %v", err)
	}
	complete, err := store.IsCloudResourceBackfillComplete(ctx)
	if err != nil {
		t.Fatalf("read completion: %v", err)
	}
	if !complete {
		t.Fatal("completion marker = false, want true")
	}
}

func TestCloudResourceAttributesBackfillAndIndexesLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live attributes backfill proof")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm`); err != nil {
		t.Fatalf("create pg_trgm: %v", err)
	}
	schema := fmt.Sprintf("eshu_attrs_backfill_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_key TEXT NOT NULL, active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (generation_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE fact_records (fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_kind TEXT NOT NULL, is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL, domain_family TEXT NOT NULL DEFAULT 'cloud_infra')`,
		postgres.MigrationSQL("graph_node_owner"),
		postgres.MigrationSQL("graph_node_owner_backfill_state"),
		postgres.MigrationSQL("graph_node_owner_cloud_resource_attrs_gin_idx"),
		postgres.MigrationSQL("graph_node_owner_cloud_resource_attrs_trgm_idx"),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply DDL: %v\nSQL: %s", err, stmt)
		}
	}

	// Seed active scope + generation and superseded generation.
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes VALUES ('scope:aws:prod', 'cloud', '123456789012', 'gen-active')`,
		`INSERT INTO scope_generations VALUES ('gen-active', 'scope:aws:prod', 'active'), ('gen-old', 'scope:aws:prod', 'superseded')`,
		`INSERT INTO fact_records VALUES
			('fact-lambda-1', 'scope:aws:prod', 'gen-active', 'aws_resource', FALSE, '{"resource_type":"aws_lambda_function","attributes":{"runtime":"nodejs26.x","package_type":"Zip","vpc_config":{"vpc_id":"vpc-prod"},"environment":{"DB_PASS":"secret"},"tags":{"owner":"core"},"role_arn":"arn:aws:iam::123456789012:role/fn"}}', 'cloud_infra'),
			('fact-superseded', 'scope:aws:prod', 'gen-old', 'aws_resource', FALSE, '{"resource_type":"aws_lambda_function","attributes":{"runtime":"nodejs18.x"}}', 'cloud_infra'),
			('fact-tombstone', 'scope:aws:prod', 'gen-active', 'aws_resource', TRUE, '{"resource_type":"aws_lambda_function","attributes":{"runtime":"nodejs20.x"}}', 'cloud_infra')`,
		`INSERT INTO graph_node_owner VALUES
			('uid-lambda-1', '2026-12-18T00:00:00Z|fact-lambda-1', '{"uid":"uid-lambda-1","resource_type":"aws_lambda_function","service_kind":"lambda","account_id":"123456789012","source_fact_id":"fact-lambda-1"}', now()),
			('uid-superseded', '2026-12-18T00:00:00Z|fact-superseded', '{"uid":"uid-superseded","resource_type":"aws_lambda_function","service_kind":"lambda","account_id":"123456789012","source_fact_id":"fact-superseded"}', now()),
			('uid-tombstone', '2026-12-18T00:00:00Z|fact-tombstone', '{"uid":"uid-tombstone","resource_type":"aws_lambda_function","service_kind":"lambda","account_id":"123456789012","source_fact_id":"fact-tombstone"}', now())`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}

	backfiller := ownerstore.CloudResourceAttributesBackfiller{DB: postgres.SQLDB{DB: db}}
	first, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
	if first.AlreadyComplete || first.RowsUpdated != 1 {
		t.Fatalf("first Run() = %+v, want AlreadyComplete=false RowsUpdated=1", first)
	}

	// Second run must be a strict idempotent no-op.
	second, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("second Run() error = %v", err)
	}
	if !second.AlreadyComplete || second.RowsUpdated != 0 {
		t.Fatalf("second Run() = %+v, want AlreadyComplete=true RowsUpdated=0", second)
	}

	// Verify allowlisted attributes persisted and secrets/tags/env stripped.
	var rawAttrs []byte
	if err := db.QueryRowContext(ctx, `SELECT winning_row->'attributes' FROM graph_node_owner WHERE uid = 'uid-lambda-1'`).Scan(&rawAttrs); err != nil {
		t.Fatalf("read backfilled attributes: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(rawAttrs, &got); err != nil {
		t.Fatalf("unmarshal backfilled attributes: %v", err)
	}
	want := map[string]any{"runtime": "nodejs26.x", "package_type": "Zip", "vpc_id": "vpc-prod"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("backfilled attributes = %#v, want %#v", got, want)
	}
	if strings.Contains(string(rawAttrs), "DB_PASS") || strings.Contains(string(rawAttrs), "tags") || strings.Contains(string(rawAttrs), "role_arn") {
		t.Fatalf("backfilled attributes leaked secret/tag/role: %s", rawAttrs)
	}

	// Verify superseded and tombstoned rows were NOT backfilled.
	var staleCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM graph_node_owner WHERE uid IN ('uid-superseded', 'uid-tombstone') AND winning_row ? 'attributes'`).Scan(&staleCount); err != nil {
		t.Fatalf("count stale backfilled rows: %v", err)
	}
	if staleCount != 0 {
		t.Fatalf("superseded/tombstoned rows received attributes: count=%d", staleCount)
	}
}
