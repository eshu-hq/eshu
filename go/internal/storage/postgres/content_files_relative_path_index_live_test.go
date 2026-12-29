// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// relativePathLifecycle135SQL is the frozen pre-squash 135 lifecycle
// statement, re-applied verbatim below (Wave 2A folded 135 into the
// baseline; the malformed-index proof needs the shipped bytes).
const relativePathLifecycle135SQL = `CREATE OR REPLACE FUNCTION eshu_content_substring_indexes_valid()
RETURNS BOOLEAN
LANGUAGE sql
STABLE
PARALLEL SAFE
AS $function$
SELECT
  EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_class AS table_relation ON table_relation.oid = index_state.indrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    JOIN pg_attribute AS indexed_attribute
      ON indexed_attribute.attrelid = table_relation.oid
     AND indexed_attribute.attnum = index_state.indkey[0]
    JOIN pg_opclass AS operator_class ON operator_class.oid = index_state.indclass[0]
    WHERE index_relation.oid = to_regclass('public.content_files_content_trgm_idx')
      AND table_relation.oid = to_regclass('public.content_files')
      AND access_method.amname = 'gin'
      AND indexed_attribute.attname = 'content'
      AND operator_class.opcname = 'gin_trgm_ops'
      AND index_state.indisvalid AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 1 AND index_state.indnatts = 1
      AND index_state.indpred IS NULL AND index_state.indexprs IS NULL
  )
  AND EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_class AS table_relation ON table_relation.oid = index_state.indrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    JOIN pg_attribute AS indexed_attribute
      ON indexed_attribute.attrelid = table_relation.oid
     AND indexed_attribute.attnum = index_state.indkey[0]
    JOIN pg_opclass AS operator_class ON operator_class.oid = index_state.indclass[0]
    WHERE index_relation.oid = to_regclass('public.content_entities_source_trgm_idx')
      AND table_relation.oid = to_regclass('public.content_entities')
      AND access_method.amname = 'gin'
      AND indexed_attribute.attname = 'source_cache'
      AND operator_class.opcname = 'gin_trgm_ops'
      AND index_state.indisvalid AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 1 AND index_state.indnatts = 1
      AND index_state.indpred IS NULL AND index_state.indexprs IS NULL
  )
  AND EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_class AS table_relation ON table_relation.oid = index_state.indrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    JOIN pg_attribute AS indexed_attribute
      ON indexed_attribute.attrelid = table_relation.oid
     AND indexed_attribute.attnum = index_state.indkey[0]
    JOIN pg_opclass AS operator_class ON operator_class.oid = index_state.indclass[0]
    WHERE index_relation.oid = to_regclass('public.content_entities_name_trgm_idx')
      AND table_relation.oid = to_regclass('public.content_entities')
      AND access_method.amname = 'gin'
      AND indexed_attribute.attname = 'entity_name'
      AND operator_class.opcname = 'gin_trgm_ops'
      AND index_state.indisvalid AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 1 AND index_state.indnatts = 1
      AND index_state.indpred IS NULL AND index_state.indexprs IS NULL
  )
  AND EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_class AS table_relation ON table_relation.oid = index_state.indrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    JOIN pg_attribute AS indexed_attribute
      ON indexed_attribute.attrelid = table_relation.oid
     AND indexed_attribute.attnum = index_state.indkey[0]
    JOIN pg_opclass AS operator_class ON operator_class.oid = index_state.indclass[0]
    WHERE index_relation.oid = to_regclass('public.content_files_relative_path_trgm_idx')
      AND table_relation.oid = to_regclass('public.content_files')
      AND access_method.amname = 'gin'
      AND indexed_attribute.attname = 'relative_path'
      AND operator_class.opcname = 'gin_trgm_ops'
      AND index_state.indisvalid AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 1 AND index_state.indnatts = 1
      AND index_state.indpred IS NULL AND index_state.indexprs IS NULL
  );
$function$;

UPDATE content_substring_index_state
SET state = 'not_built',
    build_completed_at = NULL,
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND state = 'ready'
  AND NOT eshu_content_substring_indexes_valid();

UPDATE content_substring_index_state
SET state = 'ready',
    build_completed_at = coalesce(build_completed_at, clock_timestamp()),
    failed_at = NULL,
    failure_class = '',
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND state <> 'ready'
  AND eshu_content_substring_indexes_valid();`

func TestContentFilesRelativePathIndexMigrationRecoversInvalidConcurrentBuildLive(t *testing.T) {
	ctx, database := openContentSearchIndexLiveDB(t)
	exec := SQLDB{DB: database}
	migration, _, preMigration := contentFilesRelativePathIndexMigrations(t)
	if err := applyBootstrapDefinitionsWith(ctx, exec, preMigration, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply pre-134 schema: %v", err)
	}
	if _, err := database.ExecContext(ctx, "DROP INDEX IF EXISTS content_files_relative_path_trgm_idx"); err != nil {
		t.Fatalf("drop baseline relative-path index for invalid-build proof: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
VALUES
  ('repo-a', 'shared/path.go', 'a', 'hash-a', 1, clock_timestamp()),
	  ('repo-b', 'shared/path.go', 'b', 'hash-b', 1, clock_timestamp())
`); err != nil {
		t.Fatalf("seed duplicate relative paths: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
CREATE UNIQUE INDEX CONCURRENTLY content_files_relative_path_trgm_idx
  ON content_files (relative_path)
`); err == nil {
		t.Fatal("seed invalid same-name concurrent index error = nil, want duplicate-key failure")
	}
	if valid := contentFilesRelativePathIndexValid(t, ctx, database); valid {
		t.Fatal("failed same-name concurrent index is valid, want invalid")
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	apply := func() error {
		return applyBootstrapDefinitionsWith(ctx, exec, []Definition{migration}, slog.Default(), schemaBootstrapCoordination{})
	}
	var ready sync.WaitGroup
	ready.Add(2)
	for range 2 {
		go func() {
			ready.Done()
			<-start
			errs <- apply()
		}()
	}
	ready.Wait()
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent migration recovery: %v", err)
		}
	}
	assertContentFilesRelativePathIndexDefinition(t, ctx, database)

	if err := apply(); err != nil {
		t.Fatalf("reapply recovered migration: %v", err)
	}
	var receipts int
	if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM eshu_schema_migrations
WHERE path = $1 AND variant = 'full'`, migration.Path).Scan(&receipts); err != nil {
		t.Fatalf("count migration receipts: %v", err)
	}
	if receipts != 1 {
		t.Fatalf("migration receipts = %d, want 1", receipts)
	}
}

func TestContentFilesRelativePathIndexLegacyUpgradeLive(t *testing.T) {
	ctx, database := openContentSearchIndexLiveDB(t)
	exec := SQLDB{DB: database}
	migration, lifecycle, preMigration := contentFilesRelativePathIndexMigrations(t)

	if err := applyBootstrapDefinitionsWith(ctx, exec, preMigration, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply populated pre-134 schema: %v", err)
	}
	assertContentSearchIndexState(t, database, "ready")
	if _, err := database.ExecContext(ctx, "DROP INDEX IF EXISTS content_files_relative_path_trgm_idx"); err != nil {
		t.Fatalf("drop baseline relative-path index for legacy upgrade proof: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
VALUES ('legacy-repo', 'internal/legacy-target.go', 'legacy proof', 'legacy-hash', 1, clock_timestamp())
`); err != nil {
		t.Fatalf("seed legacy indexed content: %v", err)
	}

	if err := applyBootstrapDefinitionsWith(ctx, exec, []Definition{migration}, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply tracked 134 concurrent index migration: %v", err)
	}
	assertContentFilesRelativePathIndexDefinition(t, ctx, database)
	if err := applyBootstrapDefinitionsWith(ctx, exec, []Definition{lifecycle}, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply tracked 135 lifecycle migration: %v", err)
	}
	assertContentSearchIndexState(t, database, "ready")

	var count int
	if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM content_files
WHERE eshu_require_content_substring_indexes_ready()
  AND relative_path ILIKE '%legacy-target.go%'
`).Scan(&count); err != nil {
		t.Fatalf("guarded unscoped relative-path read after legacy upgrade: %v", err)
	}
	if count != 1 {
		t.Fatalf("guarded unscoped relative-path count = %d, want 1", count)
	}
}

func TestContentFilesRelativePathIndexMalformedSameNameStaysUnreadyThenRecoversLive(t *testing.T) {
	for _, tc := range []struct {
		name string
		sql  string
	}{
		{
			name: "wrong_btree",
			sql: `CREATE INDEX content_files_relative_path_trgm_idx
ON content_files (relative_path)`,
		},
		{
			name: "partial_gin",
			sql: `CREATE INDEX content_files_relative_path_trgm_idx
ON content_files USING gin (relative_path gin_trgm_ops) WHERE relative_path <> ''`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, database := openContentSearchIndexLiveDB(t)
			exec := SQLDB{DB: database}
			migration, lifecycle, preMigration := contentFilesRelativePathIndexMigrations(t)

			if err := applyBootstrapDefinitionsWith(ctx, exec, preMigration, slog.Default(), schemaBootstrapCoordination{}); err != nil {
				t.Fatalf("apply populated pre-134 schema: %v", err)
			}
			assertContentSearchIndexState(t, database, "ready")
			if _, err := database.ExecContext(ctx, "DROP INDEX IF EXISTS content_files_relative_path_trgm_idx"); err != nil {
				t.Fatalf("drop baseline relative-path index for malformed proof: %v", err)
			}
			if _, err := database.ExecContext(ctx, tc.sql); err != nil {
				t.Fatalf("seed malformed same-name relative-path index: %v", err)
			}
			if err := applyBootstrapDefinitionsWith(ctx, exec, []Definition{migration, lifecycle}, slog.Default(), schemaBootstrapCoordination{}); err != nil {
				t.Fatalf("apply tracked 134/135 migrations with malformed index: %v", err)
			}
			assertContentSearchIndexState(t, database, "not_built")
			if err := EnsureContentSearchIndexes(ctx, exec); err == nil {
				t.Fatal("EnsureContentSearchIndexes() error = nil, want exact relative-path index validation failure")
			}
			assertContentSearchIndexState(t, database, "failed")
			if _, err := database.ExecContext(ctx, "SELECT eshu_require_content_substring_indexes_ready()"); err == nil {
				t.Fatal("guarded relative-path read error = nil, want fail-closed")
			}

			if _, err := database.ExecContext(ctx, "DROP INDEX content_files_relative_path_trgm_idx"); err != nil {
				t.Fatalf("drop malformed same-name relative-path index: %v", err)
			}
			if err := EnsureContentSearchIndexes(ctx, exec); err != nil {
				t.Fatalf("EnsureContentSearchIndexes() recovery error = %v", err)
			}
			assertContentSearchIndexState(t, database, "ready")
			assertContentFilesRelativePathIndexDefinition(t, ctx, database)
		})
	}
}

func contentFilesRelativePathIndexMigrations(t *testing.T) (Definition, Definition, []Definition) {
	t.Helper()
	// Wave 2A folded migrations 134/135 into the baseline; callers apply
	// the full baseline and drop the relative-path index to recreate the
	// pre-134 schema, then re-apply the extracted statement definitions.
	migration := baselineIndexDefinitionForTest(t, "content_files_relative_path_trgm_idx")
	lifecycle := Definition{
		Name: "content_files_relative_path_trgm_index_lifecycle",
		Path: "test/135_content_files_relative_path_trgm_index_lifecycle.sql",
		SQL:  relativePathLifecycle135SQL,
	}
	return migration, lifecycle, BootstrapDefinitions()
}

func assertContentFilesRelativePathIndexDefinition(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	if !contentFilesRelativePathIndexValid(t, ctx, database) {
		t.Fatal("content_files relative-path index is invalid, want valid")
	}
	var definition string
	if err := database.QueryRowContext(
		ctx,
		"SELECT pg_get_indexdef('public.content_files_relative_path_trgm_idx'::regclass)",
	).Scan(&definition); err != nil {
		t.Fatalf("read relative-path index definition: %v", err)
	}
	for _, fragment := range []string{"USING gin", "(relative_path gin_trgm_ops)"} {
		if !strings.Contains(definition, fragment) {
			t.Fatalf("relative-path index definition = %q, missing %q", definition, fragment)
		}
	}
}

func contentFilesRelativePathIndexValid(t *testing.T, ctx context.Context, database *sql.DB) bool {
	t.Helper()
	var valid bool
	if err := database.QueryRowContext(ctx, `
SELECT i.indisvalid AND i.indisready
FROM pg_index AS i
JOIN pg_class AS c ON c.oid = i.indexrelid
WHERE c.relname = 'content_files_relative_path_trgm_idx'`).Scan(&valid); err != nil {
		t.Fatalf("read relative-path index validity: %v", err)
	}
	return valid
}
