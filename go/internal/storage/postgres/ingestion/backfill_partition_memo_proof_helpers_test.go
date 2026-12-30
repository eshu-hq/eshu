// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

const deferredPartitionMemoProofSchemaSQL = testfixtures.DeferredPartitionMemoProofSchemaSQL

var reopenWaitingWakeProofTablesSQL = reducerWaitingItemsSchemaSQLForTest()

func reducerWaitingItemsSchemaSQLForTest() string {
	for _, def := range migrations.BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		var out strings.Builder
		for _, head := range []string{
			"CREATE TABLE IF NOT EXISTS reducer_waiting_items (",
			"CREATE INDEX IF NOT EXISTS reducer_waiting_items_wake_idx",
			"CREATE INDEX IF NOT EXISTS reducer_waiting_items_reason_idx",
		} {
			start := strings.Index(def.SQL, head)
			if start < 0 {
				panic("001 baseline is missing reducer_waiting_items DDL: " + head)
			}
			if strings.HasPrefix(head, "CREATE TABLE") {
				end := strings.Index(def.SQL[start:], "\n);\n")
				if end < 0 {
					panic("001 baseline has unterminated reducer_waiting_items table")
				}
				out.WriteString(def.SQL[start : start+end+len("\n);\n")])
			} else {
				end := strings.Index(def.SQL[start:], ";\n")
				if end < 0 {
					panic("001 baseline has unterminated index: " + head)
				}
				out.WriteString(def.SQL[start : start+end+len(";\n")])
			}
		}
		return out.String()
	}
	panic("001 baseline missing")
}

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

const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS container_image_identity_v2_required BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS container_image_identity_v2_authorized_status TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS container_image_identity_v3_required BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS container_image_identity_v3_authorized_status TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS provenance_edge_identity_upgrade_required BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS cross_scope_replay_required BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS reopened_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS last_requeue_reason TEXT NULL,
    ADD COLUMN IF NOT EXISTS replay_attempt_baseline BIGINT NOT NULL DEFAULT 0
`

var reopenPartitionMemoProofSchemaSQL = deferredPartitionMemoProofSchemaSQL +
	reopenWaitingWakeProofTablesSQL + `
CREATE TABLE fact_work_items (
    work_item_id    TEXT PRIMARY KEY,
    scope_id        TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id   TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    stage           TEXT NOT NULL,
    domain          TEXT NOT NULL,
    conflict_domain TEXT NOT NULL DEFAULT 'scope',
    conflict_key    TEXT NULL,
    status          TEXT NOT NULL,
    attempt_count   INTEGER NOT NULL DEFAULT 0,
    lease_owner     TEXT NULL,
    claim_until     TIMESTAMPTZ NULL,
    visible_at      TIMESTAMPTZ NULL,
    last_attempt_at TIMESTAMPTZ NULL,
    next_attempt_at TIMESTAMPTZ NULL,
    failure_class   TEXT NULL,
    failure_message TEXT NULL,
    failure_details TEXT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    reopened_at     TIMESTAMPTZ NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL
);

CREATE TABLE shared_projection_acceptance (
    scope_id                TEXT NOT NULL,
    acceptance_unit_id      TEXT NOT NULL,
    source_run_id           TEXT NOT NULL,
    generation_id           TEXT NOT NULL,
    accepted_at             TIMESTAMPTZ NOT NULL,
    updated_at              TIMESTAMPTZ NOT NULL,
    generation_ingested_at  TIMESTAMPTZ NULL,
    CONSTRAINT shared_projection_acceptance_pkey PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id)
);
`

func provisionReopenPartitionMemoSchema(t *testing.T, db *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	schemaName := fmt.Sprintf("reopen_partition_memo_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if _, err := db.ExecContext(ctx, reopenPartitionMemoProofSchemaSQL); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}
	if _, err := db.ExecContext(ctx, reducerClaimCapabilityColumnsSchemaSQL); err != nil {
		t.Fatalf("add queue capability columns: %v", err)
	}
	if _, err := db.ExecContext(ctx, pgshared.RelationshipSchemaSQL); err != nil {
		t.Fatalf("apply shipped relationship schema: %v", err)
	}
	for _, table := range []string{
		"deployable_unit_reopen_fingerprints",
		"workload_materialization_reopen_fingerprints",
		"service_catalog_correlation_reopen_fingerprints",
		"container_identity_reopen_epochs",
		"aws_drift_reopen_fingerprints",
		"deferred_maintenance_reopen_owed",
	} {
		applyBaselineTableForTest(t, ctx, db, table)
	}
	return schemaName
}

func applyBaselineTableForTest(t *testing.T, ctx context.Context, db *sql.DB, table string) {
	t.Helper()
	for _, def := range migrations.BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		head := "CREATE TABLE IF NOT EXISTS " + table + " ("
		start := strings.Index(def.SQL, head)
		if start < 0 {
			continue
		}
		end := strings.Index(def.SQL[start:], "\n);\n")
		if end < 0 {
			t.Fatalf("baseline table statement for %s is unterminated", table)
		}
		stmt := def.SQL[start:start+end+len("\n);")] + "\n"
		needle := "AND conrelid = '" + table + "'::regclass"
		rest := def.SQL
		for {
			idx := strings.Index(rest, needle)
			if idx < 0 {
				break
			}
			blockStart := strings.LastIndex(rest[:idx], "DO $baseline_guard$")
			relEnd := strings.Index(rest[idx:], "$baseline_guard$;")
			if blockStart < 0 || relEnd < 0 {
				t.Fatalf("baseline constraint block for %s is malformed", table)
			}
			stmt += rest[blockStart:idx+relEnd+len("$baseline_guard$;")] + "\n"
			rest = rest[idx+len(needle):]
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply baseline table %s: %v", table, err)
		}
		return
	}
	t.Fatalf("001 baseline has no CREATE TABLE for %s", table)
}

func seedSucceededReopenWorkItem(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID, scopeID, genID, domain string,
	at time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items
  (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', $4, 'succeeded', '{}'::jsonb, $5, $5)`,
		workItemID, scopeID, genID, domain, at); err != nil {
		t.Fatalf("seed succeeded %s work item %q: %v", domain, workItemID, err)
	}
}

func workItemStatus(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(
		ctx,
		"SELECT status FROM fact_work_items WHERE work_item_id = $1", workItemID,
	).Scan(&status); err != nil {
		t.Fatalf("read status for work item %q: %v", workItemID, err)
	}
	return status
}
