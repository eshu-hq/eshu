// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

const deferredPartitionMemoProofSchemaSQL = testfixtures.DeferredPartitionMemoProofSchemaSQL

func openDeferredPartitionMemoProofDB(t *testing.T, dsn string) *sql.DB {
	return testfixtures.OpenDeferredPartitionMemoProofDB(t, dsn)
}

func provisionDeferredPartitionMemoSchema(t *testing.T, db *sql.DB) string {
	t.Helper()
	schemaName := testfixtures.ProvisionDeferredPartitionMemoSchema(t, db)
	// The phase-commit wake runs inside the backfill fan-in, so the proof schema
	// carries the waiting set-aside (empty; the wake then no-ops) plus a minimal
	// fact_work_items for the wake's reopen UPDATE.
	if _, err := db.ExecContext(context.Background(), reopenWaitingWakeProofTablesSQL+`
CREATE TABLE fact_work_items (
    work_item_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    stage TEXT NOT NULL,
    domain TEXT NOT NULL,
    status TEXT NOT NULL,
    lease_owner TEXT,
    claim_until TIMESTAMPTZ,
    visible_at TIMESTAMPTZ,
    next_attempt_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,
    reopened_at TIMESTAMPTZ,
    last_requeue_reason TEXT
);`); err != nil {
		t.Fatalf("create deferred partition memo proof wake tables: %v", err)
	}
	return schemaName
}

// indexArgoCDManifestScopeFact merges one seeded raw-SQL fact into its
// generation's argocd_manifest_scope_index row via the production streaming
// observer and upsert so tests exercise the real index writer end-to-end.
func indexArgoCDManifestScopeFact(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, factKind, payload string,
	updatedAt time.Time,
) {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("decode fact payload for %q/%q: %v", scopeID, generationID, err)
	}
	observer := backfill.NewArgoCDManifestScopeObserver()
	if err := observer.Observe([]facts.Envelope{{FactKind: factKind, Payload: decoded}}); err != nil {
		t.Fatalf("observe fact for %q/%q: %v", scopeID, generationID, err)
	}
	if err := backfill.UpsertArgoCDManifestScopeIndex(
		ctx, SQLDB{DB: db}, observer.Entry(scopeID, generationID), "", updatedAt,
	); err != nil {
		t.Fatalf("upsert argocd manifest scope index for %q/%q: %v", scopeID, generationID, err)
	}
}

// memoProofFixture is one scope/generation/repository triple the tests below
// seed and drive through the real backfill.
type memoProofFixture struct {
	scopeID  string
	genID    string
	repoID   string
	repoName string
}

func seedMemoProofScopesAndFacts(t *testing.T, ctx context.Context, db *sql.DB,
	fixtures []memoProofFixture, crossRefs map[string]string, base time.Time,
) {
	shared := make([]testfixtures.MemoProofFixture, len(fixtures))
	for i, fixture := range fixtures {
		shared[i] = testfixtures.MemoProofFixture{
			ScopeID: fixture.scopeID, GenID: fixture.genID,
			RepoID: fixture.repoID, RepoName: fixture.repoName,
		}
	}
	testfixtures.SeedMemoProofScopesAndFacts(t, ctx, db, shared, crossRefs, base)
}

func countMemoRows(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM deferred_backfill_partition_memo").Scan(&count); err != nil {
		t.Fatalf("count memo rows: %v", err)
	}
	return count
}

func countEvidenceRows(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM relationship_evidence_facts").Scan(&count); err != nil {
		t.Fatalf("count evidence rows: %v", err)
	}
	return count
}

func evidenceEdgeSet(t *testing.T, ctx context.Context, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT source_repo_id, target_repo_id FROM relationship_evidence_facts")
	if err != nil {
		t.Fatalf("query evidence edges: %v", err)
	}
	defer func() { _ = rows.Close() }()
	edges := make(map[string]bool)
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			t.Fatalf("scan evidence edge: %v", err)
		}
		edges[source+"->"+target] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate evidence edges: %v", err)
	}
	return edges
}
