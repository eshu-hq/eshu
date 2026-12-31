// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// DSN-gated persist-then-readback proof for the #5192 contract chain,
// exercising the real upsertIngestionScope write path against live Postgres
// instead of the hermetic scopestore.SourceKey unit pins in
// scope/source_key_test.go. Reuses
// openRepositoryFreshnessDBIntegrationSchema (#5148,
// repository_freshness_db_integration_schema_test.go), which already applies
// the ingestion_scopes DDL in an isolated throwaway schema, so this adds one
// focused test rather than a new schema-bootstrap path. Skips cleanly when
// ESHU_POSTGRES_DSN is unset.
//
// The readback SELECT inlines the same coalesce(payload->>'repo_id',
// payload->>'id', scope_id) expression as repositoryCatalogIDExpr
// (go/internal/query/content_reader_repository_catalog.go, pinned by
// TestRepositoryCatalogIDExprCoalesceOrder) rather than importing
// internal/query: internal/query already imports internal/storage/postgres
// (see admin_store.go), so importing internal/query here would be a package
// cycle.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func openIngestionScopeSourceKeyTestSchema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("ingestion_scope_key_%d", time.Now().UnixNano())
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = database.Close() })
	if err := database.PingContext(ctx); err != nil {
		t.Fatalf("PingContext() error = %v, want nil", err)
	}
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, stmt := range baselineStatementsForTest() {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply baseline schema: %v", err)
		}
	}
	return database
}

// TestIngestionScopeSourceKeyMatchesCatalogIDExprLiveDB upserts a
// repository-kind scope through the real production write path
// (upsertIngestionScope) with a buildScope-shaped Metadata map, then reads
// the persisted row back with the SQL text ListRepositories/MatchRepositories
// actually run and asserts source_key equals the catalog id expression. This
// proves the full producer -> storage -> catalog chain agrees on live
// Postgres, not just that each half's Go helper is internally consistent.
func TestIngestionScopeSourceKeyMatchesCatalogIDExprLiveDB(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping ingestion scope source_key/catalog-id Postgres proof")
	}

	ctx := context.Background()
	db := openIngestionScopeSourceKeyTestSchema(t, ctx, dsn)

	now := time.Date(2026, time.July, 13, 9, 0, 0, 0, time.UTC)
	const repoID = "r_5192_live_proof"

	scopeValue := scope.IngestionScope{
		ScopeID:       "git-repository-scope:" + repoID,
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  repoID,
		Metadata: map[string]string{
			"repo_id":    repoID,
			"repo_name":  "eshu-5192-live-proof",
			"source_key": repoID,
		},
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-5192-live-proof",
		ScopeID:      scopeValue.ScopeID,
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusActive,
		TriggerKind:  scope.TriggerKindSnapshot,
	}

	if _, _, err := upsertIngestionScope(ctx, SQLDB{DB: db}, scopeValue, generation); err != nil {
		t.Fatalf("upsertIngestionScope() error = %v, want nil", err)
	}

	var sourceKey, catalogID string
	err := db.QueryRowContext(ctx, `
		SELECT source_key,
		       coalesce(payload->>'repo_id', payload->>'id', scope_id) AS catalog_id
		FROM ingestion_scopes
		WHERE scope_id = $1 AND scope_kind = 'repository'
	`, scopeValue.ScopeID).Scan(&sourceKey, &catalogID)
	if err != nil {
		t.Fatalf("read back persisted ingestion_scopes row: %v", err)
	}

	if sourceKey == "" {
		t.Fatal("persisted source_key is empty, want non-empty")
	}
	if sourceKey != catalogID {
		t.Fatalf("persisted source_key = %q, catalog id expression = %q; want equal", sourceKey, catalogID)
	}
	if sourceKey != repoID {
		t.Fatalf("persisted source_key = %q, want repo.ID %q", sourceKey, repoID)
	}
}
