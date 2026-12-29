// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// TestRelationshipFamilyCandidateIndexMigratesExistingDeployment is the
// existing-deployment idempotency regression for #5483 C2. This repository
// re-executes every migration on every boot with no version ledger, and
// `CREATE INDEX ... IF NOT EXISTS <name>` matches only the index NAME, not its
// definition. So a same-name edit to the relationship-family candidate partial
// index's WHERE (adding the Flux GitRepository arm) would be a SILENT NO-OP on
// any deployment where the original index already exists — the index would keep
// its old predicate forever and never cover Flux rows, defeating the partial
// index for the deferred backfill's Flux path (a scale performance regression,
// correctness still held by the predicate SQL).
//
// The fresh-DB live tests cannot catch this because they create the index new
// (already with the Flux arm). This test simulates the EXISTING-deployment path:
// it first creates the LEGACY-name index with an OLD Flux-less predicate, THEN
// applies the C2 relationship-family index migrations, and asserts the covering
// index now includes the Flux arm and the legacy index is gone.
//
// RED on the pre-fix same-name approach: applying `CREATE ... IF NOT EXISTS
// <legacy-name>` over the pre-existing legacy index is a no-op, so no index
// gains the Flux arm. GREEN after the rename fix: 059 creates the _v2 index WITH
// the Flux arm (a new name, so IF NOT EXISTS actually builds it) and 068 drops
// the legacy index.
func TestRelationshipFamilyCandidateIndexMigratesExistingDeployment(t *testing.T) {
	dsn := testfixtures.DSNForDeferredPartitionMemoProof(t)
	ctx := context.Background()
	db := openDeferredPartitionMemoProofDB(t, dsn)
	schemaName := provisionDeferredPartitionMemoSchema(t, db)

	const legacyIndexName = "fact_records_relationship_family_scope_generation_idx"

	// Simulate an existing deployment that applied the ORIGINAL migration 059:
	// the legacy-name partial index with a Flux-less WHERE. CONCURRENTLY DDL
	// runs in autocommit (never a transaction block).
	if _, err := db.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS `+legacyIndexName+`
    ON fact_records (scope_id, generation_id, observed_at, fact_id)
    WHERE fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
      AND lower(COALESCE(payload->>'artifact_type', '')) = 'argocd'`); err != nil {
		t.Fatalf("seed legacy relationship-family index: %v", err)
	}
	// Precondition: the seeded legacy index must NOT cover Flux, so the
	// post-migration assertion proves the migration performed the update rather
	// than observing a pre-existing state.
	if fluxCoveringIndexPresent(t, ctx, db, schemaName) {
		t.Fatal("precondition failed: the seeded legacy index already covers Flux; it must be Flux-less")
	}

	// Apply the shipped _v2 index statement from the baseline (adapted to
	// this hand-rolled non-partitioned table), then the frozen legacy drop.
	if _, err := db.ExecContext(ctx, relationshipFamilyV2IndexSQL(t)); err != nil {
		t.Fatalf("apply relationship-family v2 index: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+legacyIndexName); err != nil {
		t.Fatalf("drop legacy relationship-family index: %v", err)
	}

	// The covering index must now include the Flux GitRepository arm. On the
	// pre-fix same-name code this is false (the legacy index was never rebuilt).
	if !fluxCoveringIndexPresent(t, ctx, db, schemaName) {
		t.Fatal("after applying the C2 migrations on an existing deployment, no fact_records index covers " +
			"the Flux GitRepository arm; the same-name CREATE IF NOT EXISTS silently kept the old predicate")
	}
	// The legacy-name index must be dropped so it no longer shadows the v2 index.
	if indexExists(t, ctx, db, schemaName, legacyIndexName) {
		t.Fatalf("legacy index %q still exists after migration; the drop migration did not run", legacyIndexName)
	}
}

// relationshipFamilyV2IndexSQL extracts the shipped _v2 relationship-family
// index statement from the v1 baseline and adapts its per-partition name and
// table to this proof's hand-rolled non-partitioned fact_records. The
// predicate bytes (including the Flux arm) are the baseline's verbatim.
func relationshipFamilyV2IndexSQL(t *testing.T) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		head := "CREATE INDEX IF NOT EXISTS fact_records_relationship_family_scope_generation_idx_v2_code ON fact_records_code"
		start := strings.Index(def.SQL, head)
		if start < 0 {
			continue
		}
		end := strings.Index(def.SQL[start:], ";\n")
		if end < 0 {
			t.Fatalf("baseline relationship-family index statement is unterminated")
		}
		stmt := def.SQL[start : start+end+1]
		stmt = strings.Replace(stmt, "_v2_code ON fact_records_code", "_v2 ON fact_records", 1)
		if !strings.Contains(stmt, "flux_git_repositories") {
			t.Fatalf("baseline relationship-family index lost its Flux arm:\n%s", stmt)
		}
		return stmt
	}
	t.Fatal("001 baseline has no relationship-family v2 index statement")
	return ""
}

// fluxCoveringIndexPresent reports whether any index on fact_records in the
// given schema has a definition mentioning the Flux GitRepository parsed bucket
// — i.e. the partial-index WHERE actually gained the Flux arm.
func fluxCoveringIndexPresent(t *testing.T, ctx context.Context, db *sql.DB, schemaName string) bool {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_indexes
WHERE schemaname = $1
  AND tablename = 'fact_records'
  AND indexdef LIKE '%flux_git_repositories%'`, schemaName).Scan(&count); err != nil {
		t.Fatalf("query flux-covering index presence: %v", err)
	}
	return count > 0
}

// indexExists reports whether a named index exists on fact_records in the schema.
func indexExists(t *testing.T, ctx context.Context, db *sql.DB, schemaName, indexName string) bool {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_indexes
WHERE schemaname = $1
  AND tablename = 'fact_records'
  AND indexname = $2`, schemaName, indexName).Scan(&count); err != nil {
		t.Fatalf("query index existence: %v", err)
	}
	return count > 0
}
