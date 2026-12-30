// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// ApplyShippedMigrations replays every shipped migration definition against
// a fresh empty public database, failing on the first error. It exists for
// internal (package foo) proof helpers that cannot import the root postgres
// package for ApplyBootstrap because root imports those leaf packages.
func ApplyShippedMigrations(ctx context.Context, database *sql.DB) error {
	for _, def := range migrations.BootstrapDefinitions() {
		if _, err := database.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

// SeedAWSCloudRuntimeDriftScope inserts (or updates) one ingestion_scopes
// row. activeGenerationID may be empty to leave the scope with no active
// generation (the pre-activation shape the drift readiness defer targets).
func SeedAWSCloudRuntimeDriftScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	scopeKind string,
	activeGenerationID string,
	now time.Time,
) {
	t.Helper()

	var activeGen any
	if activeGenerationID != "" {
		activeGen = activeGenerationID
	}
	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO ingestion_scopes
		  (scope_id, scope_kind, source_system, source_key, collector_kind,
		   partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, $2, 'aws', $1, 'aws', $1, $3, $3, 'active', $4, '{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id`,
		scopeID, scopeKind, now, activeGen,
	); err != nil {
		t.Fatalf("seed ingestion_scopes %s: %v", scopeID, err)
	}
}

// SeedAWSCloudRuntimeDriftGeneration inserts one scope_generations row at the
// given status ('pending', 'active', or 'failed').
func SeedAWSCloudRuntimeDriftGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	generationID string,
	scopeID string,
	status string,
	now time.Time,
) {
	t.Helper()

	var activatedAt any
	if status == "active" {
		activatedAt = now
	}
	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO scope_generations
		  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES ($1, $2, 'manual', $3, $3, $4, $5)
		ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status, activated_at = EXCLUDED.activated_at`,
		generationID, scopeID, now, status, activatedAt,
	); err != nil {
		t.Fatalf("seed scope_generations %s: %v", generationID, err)
	}
}

// DriftARNPlanNode is the slice of an EXPLAIN (ANALYZE, BUFFERS, FORMAT
// JSON) node the drift state-join plan proofs read.
type DriftARNPlanNode struct {
	NodeType         string             `json:"Node Type"`
	RelationName     string             `json:"Relation Name"`
	IndexName        string             `json:"Index Name"`
	ActualLoops      float64            `json:"Actual Loops"`
	ActualRows       float64            `json:"Actual Rows"`
	SharedHitBlocks  int64              `json:"Shared Hit Blocks"`
	SharedReadBlocks int64              `json:"Shared Read Blocks"`
	Plans            []DriftARNPlanNode `json:"Plans"`
}

// Walk visits the node and every descendant.
func (n DriftARNPlanNode) Walk(visit func(DriftARNPlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.Walk(visit)
	}
}
