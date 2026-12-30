// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// generation_retention_root_shareback_helpers_test.go holds copies of
// the generation_retention harness helpers that root-retained proofs
// still share after the cluster moved to retention/generation; the
// originals live there.

var (
	generationRetentionRowCountCacheQueries = generation.RowCountCacheQueries
	awsRuntimeResourceRowFromPayload        = drift.AWSRuntimeResourceRowFromPayload
	awsRuntimeStateRowFromPayload           = drift.AWSRuntimeStateRowFromPayload
	buildAWSCloudRuntimeDriftFindingQuery   = drift.BuildAWSCloudRuntimeDriftFindingQuery
)

func execSQL(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func explainTextLines(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

const (
	generationRetentionCandidateQuery                          = statements.CandidateQuery
	generationRetentionTargetedCandidateQuery                  = statements.TargetedCandidateLock
	generationRetentionRowCountsQuery                          = generation.RowCountsQuery
	insertGenerationRetentionEventQuery                        = generation.InsertGenerationRetentionEventQuery
	deleteSharedProjectionIntentsForGenerationsQuery           = generation.DeleteSharedProjectionIntentsForGenerationsQuery
	deleteSharedProjectionUnroutableIntentsForGenerationsQuery = generation.DeleteSharedProjectionUnroutableIntentsForGenerationsQuery
	pruneContentFileReferencesForGenerationsQuery              = generation.PruneContentFileReferencesForGenerationsQuery
	pruneContentEntitiesForGenerationsQuery                    = generation.PruneContentEntitiesForGenerationsQuery
	pruneContentFilesForGenerationsQuery                       = generation.PruneContentFilesForGenerationsQuery
	deleteScopeGenerationsForRetentionQuery                    = generation.DeleteScopeGenerationsForRetentionQuery
	generationRetentionChunkPageQuery                          = generation.ChunkPageQuery
	generationRetentionChunkDeleteFactsQuery                   = generation.ChunkDeleteFactsQuery
	generationRetentionChunkDeleteSupportsQuery                = statements.SupportsPredrainDelete
	generationRetentionChunkPruneFilesQuery                    = generation.ChunkPruneFilesQuery
	generationRetentionChunkPruneEntitiesQuery                 = generation.ChunkPruneEntitiesQuery
	generationRetentionChunkDeleteMirrorOrphansQuery           = generation.ChunkDeleteMirrorOrphansQuery
	generationRetentionKeyIndexesQuery                         = generation.KeyIndexesQuery
	generationRetentionWorkMemStatement                        = generation.WorkMemStatement
	listActiveReplatformingScopesSQL                           = drift.ListActiveReplatformingScopesSQL
	listScopedActiveReplatformingScopesSQL                     = drift.ListScopedActiveReplatformingScopesSQL
)

func openGenerationRetentionMigratedSchema(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		// The reducer contention gate sets the require flag so a renamed DSN
		// variable fails the lane instead of skipping the proof there.
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but neither ESHU_POSTGRES_TEST_DSN nor ESHU_POSTGRES_DSN is set", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the migrated-schema retention proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive Postgres administrative DSN: %v", err)
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but ESHU_POSTGRES_DISPOSABLE is not 1: the migrated-schema proof clones a database and cannot run half-isolated", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the migrated-schema retention proof on a cloned database")
	}
	// Clones the process isolated template (#10148 PR-B) instead of
	// bootstrapping again.
	template := postgresproof.OpenIsolatedBootstrapTemplate(t, admin, optIn, 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		})
	_, database := postgresproof.OpenIsolatedBootstrapTemplateClone(t, admin, optIn, 5*time.Minute, template)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

func remainingScopeGenerations(t *testing.T, ctx context.Context, database *sql.DB, ids []string) map[string]bool {
	t.Helper()
	remaining := make(map[string]bool, len(ids))
	rows, err := database.QueryContext(ctx, `SELECT generation_id FROM scope_generations WHERE generation_id = ANY($1::text[])`, ids)
	if err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan remaining generation: %v", err)
		}
		remaining[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	return remaining
}

const generationRetentionMigratedSchemaRequiredEnv = "ESHU_REQUIRE_RETENTION_MIGRATED_SCHEMA_PROOF"

type retentionStatement struct {
	name     string
	sql      string
	required []string
}

type retentionProbeCorpus struct {
	prefix     string
	scopes     int
	superseded int
	entities   int
	files      int
	filler     int
	old        bool
	padding    int
}

const retentionProbePadding = 400

func execRetentionSeed(t *testing.T, ctx context.Context, database *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, statement, args...); err != nil {
		t.Fatalf("seed retention probe: %v\n%s", err, statement)
	}
}

func seedRetentionProbeCorpus(t *testing.T, ctx context.Context, database *sql.DB, c retentionProbeCorpus) {
	t.Helper()
	supersededAt := "now()"
	if c.old {
		supersededAt = "now() - interval '30 days' + g * interval '1 minute'"
	}
	execRetentionSeed(t, ctx, database, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
SELECT $1 || s, 'repository', 'git', $1 || s, 'git', $1 || s, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $2::int) s`, c.prefix, c.scopes)
	execRetentionSeed(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
SELECT $1 || s || '-g' || g, $1 || s, 'snapshot', now(), now(), 'superseded', `+supersededAt+`
FROM generate_series(1, $2::int) s, generate_series(0, $3::int - 1) g`, c.prefix, c.scopes, c.superseded)
	execRetentionSeed(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT $1 || s || '-act', $1 || s, 'snapshot', now(), now(), 'active' FROM generate_series(1, $2::int) s`,
		c.prefix, c.scopes)
	execRetentionSeed(t, ctx, database, `
UPDATE ingestion_scopes SET active_generation_id = scope_id || '-act'
WHERE scope_id IN (SELECT $1 || s FROM generate_series(1, $2::int) s)`, c.prefix, c.scopes)
	facts := []struct {
		kind, key, shift string
		count            int
	}{
		{"content_entity", "k", "50", c.entities},
		{"file", "k", "10", c.files},
		{"content", "k", "0", c.filler},
	}
	padding := retentionProbePadding
	if c.padding > 0 {
		padding = c.padding
	}
	for _, f := range facts {
		if f.count == 0 {
			continue
		}
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT gen.generation_id || '/' || $4 || '/' || k, gen.scope_id, gen.generation_id, $4,
    gen.generation_id || '/' || $4 || '/' || k, 'git', gen.generation_id || '/' || $4 || '/' || k, now(), now(),
    jsonb_build_object(
        'repo_id', 'repo-' || gen.scope_id,
        'entity_id', 'e-' || gen.scope_id || '-' || k,
        'relative_path', 'p-' || k,
        'pad', repeat('x', $7::int)),
    fact_domain_family($4)
FROM (
    SELECT $1 || s || CASE WHEN i = $3::int THEN '-act' ELSE '-g' || i END AS generation_id,
           $1 || s AS scope_id, i
    FROM generate_series(1, $2::int) s, generate_series(0, $3::int) i
) AS gen,
LATERAL generate_series(gen.i * $6::int, gen.i * $6::int + $5::int - 1) k`,
			c.prefix, c.scopes, c.superseded, f.kind, f.count, f.shift, padding)
	}
	maxEntity := c.superseded*50 + c.entities
	maxFile := c.superseded*10 + c.files
	contentSteps := []struct {
		statement string
		limit     int
	}{
		{`INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, source_cache, indexed_at)
SELECT 'e-' || $1 || s || '-' || k, 'repo-' || $1 || s, 'p-' || k, 'Function', 'n', 1, 2, 'x', now()
FROM generate_series(1, $2::int) s, generate_series(0, $3::int - 1) k`, maxEntity},
		{`INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
SELECT 'repo-' || $1 || s, 'p-' || k, 'x', 'h', 1, now()
FROM generate_series(1, $2::int) s, generate_series(0, $3::int - 1) k`, maxFile},
		{`INSERT INTO content_file_references (repo_id, relative_path, reference_kind, reference_value, indexed_at)
SELECT 'repo-' || $1 || s, 'p-' || k, 'import', 'v' || r, now()
FROM generate_series(1, $2::int) s, generate_series(0, $3::int - 1) k, generate_series(1, 2) r`, maxFile},
		{`INSERT INTO infra_resource_entities (entity_id, repo_id, relative_path, label, entity_name, updated_at)
SELECT 'e-' || $1 || s || '-' || k, 'repo-' || $1 || s, 'p-' || k, 'TerraformResource', 'n', now()
FROM generate_series(1, $2::int) s, generate_series(0, $3::int - 1) k WHERE k % 7 = 0`, maxEntity},
	}
	for _, step := range contentSteps {
		execRetentionSeed(t, ctx, database, step.statement, c.prefix, c.scopes, step.limit)
	}
}

func retentionProbeCandidates(c retentionProbeCorpus, perScope int) []string {
	ids := make([]string, 0, c.scopes*perScope)
	for g := 0; g < perScope; g++ {
		for s := 1; s <= c.scopes; s++ {
			ids = append(ids, fmt.Sprintf("%s%d-g%d", c.prefix, s, g))
		}
	}
	return ids
}

func disableRetentionProbeAutovacuum(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	for _, table := range []string{
		"fact_records", "scope_generations", "ingestion_scopes", "content_entities",
		"content_files", "content_file_references", "infra_resource_entities",
	} {
		if table == "fact_records" {
			for _, fam := range allEightFactRecordPartitions {
				execRetentionSeed(t, ctx, database, "ALTER TABLE fact_records_"+fam+" SET (autovacuum_enabled = false)")
			}
			continue
		}
		execRetentionSeed(t, ctx, database, "ALTER TABLE "+table+" SET (autovacuum_enabled = false)")
	}
}

func analyzeRetentionProbeTables(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	execRetentionSeed(t, ctx, database, `ANALYZE fact_records, scope_generations, ingestion_scopes,
    content_entities, content_files, content_file_references, infra_resource_entities`)
}

var retentionPlanStatements = []retentionStatement{
	{"row_counts", generationRetentionRowCountsQuery, []string{"fact_records_content_entity_key_idx", "fact_records_file_key_idx"}},
	{"prune_refs", pruneContentFileReferencesForGenerationsQuery, []string{"fact_records_file_key_idx"}},
	{"prune_entities", pruneContentEntitiesForGenerationsQuery, []string{"fact_records_content_entity_key_idx"}},
	{"prune_files", pruneContentFilesForGenerationsQuery, []string{"fact_records_file_key_idx"}},
}

const legacyGenerationRetentionRowCountsQuery = `
WITH generation_retention_row_counts AS (
    SELECT candidate.generation_id, candidate.rank
    FROM unnest($1::text[]) WITH ORDINALITY AS candidate(generation_id, rank)
),
doomed_files AS (
    SELECT row.payload->>'repo_id' AS repo_id,
           row.payload->>'relative_path' AS relative_path,
           max(candidate.rank) AS attributed_rank
    FROM fact_records AS row
    LEFT JOIN generation_retention_row_counts AS candidate
      ON candidate.generation_id = row.generation_id
    WHERE row.fact_kind = 'file'
      AND row.is_tombstone = FALSE
      AND row.payload->>'repo_id' <> ''
      AND row.payload->>'relative_path' <> ''
    GROUP BY 1, 2
    HAVING bool_or(candidate.rank IS NOT NULL)
       AND NOT bool_or(candidate.rank IS NULL)
),
doomed_entities AS (
    SELECT row.payload->>'repo_id' AS repo_id,
           row.payload->>'entity_id' AS entity_id,
           max(candidate.rank) AS attributed_rank
    FROM fact_records AS row
    LEFT JOIN generation_retention_row_counts AS candidate
      ON candidate.generation_id = row.generation_id
    WHERE row.fact_kind = 'content_entity'
      AND row.is_tombstone = FALSE
      AND row.payload->>'repo_id' <> ''
      AND row.payload->>'entity_id' <> ''
    GROUP BY 1, 2
    HAVING bool_or(candidate.rank IS NOT NULL)
       AND NOT bool_or(candidate.rank IS NULL)
)
SELECT candidate.generation_id, 'fact_records' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN fact_records AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'fact_work_items' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN fact_work_items AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'fact_replay_events' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN fact_replay_events AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'semantic_extraction_jobs' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN semantic_extraction_jobs AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'shared_projection_acceptance' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN shared_projection_acceptance AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'graph_projection_phase_state' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN graph_projection_phase_state AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'graph_projection_phase_repair_queue' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN graph_projection_phase_repair_queue AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'iac_reachability_rows' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN iac_reachability_rows AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'shared_projection_intents' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN shared_projection_intents AS row
  ON candidate.generation_id = row.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'content_file_references' AS table_name, COUNT(ref.repo_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN doomed_files AS file
  ON file.attributed_rank = candidate.rank
LEFT JOIN content_file_references AS ref
  ON ref.repo_id = file.repo_id
 AND ref.relative_path = file.relative_path
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'content_entities' AS table_name, COUNT(entity.entity_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN doomed_entities AS candidate_entity
  ON candidate_entity.attributed_rank = candidate.rank
LEFT JOIN content_entities AS entity
  ON entity.repo_id = candidate_entity.repo_id
 AND entity.entity_id = candidate_entity.entity_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'infra_resource_entities' AS table_name, COUNT(mirror.entity_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN doomed_entities AS candidate_entity
  ON candidate_entity.attributed_rank = candidate.rank
LEFT JOIN infra_resource_entities AS mirror
  ON mirror.entity_id = candidate_entity.entity_id
 AND mirror.repo_id = candidate_entity.repo_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'content_files' AS table_name, COUNT(content_file.relative_path) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN doomed_files AS file
  ON file.attributed_rank = candidate.rank
LEFT JOIN content_files AS content_file
  ON content_file.repo_id = file.repo_id
 AND content_file.relative_path = file.relative_path
GROUP BY candidate.generation_id
`

const legacyPruneContentFileReferencesForGenerationsQuery = `
WITH doomed AS (
    SELECT payload->>'repo_id' AS repo_id, payload->>'relative_path' AS relative_path
    FROM fact_records
    WHERE fact_kind = 'file' AND is_tombstone = FALSE
      AND payload->>'repo_id' <> '' AND payload->>'relative_path' <> ''
    GROUP BY 1, 2
    HAVING bool_or(generation_id = ANY($1::text[]))
       AND NOT bool_or(generation_id <> ALL($1::text[]))
)
DELETE FROM content_file_references AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.relative_path = d.relative_path
`

const legacyPruneContentEntitiesForGenerationsQuery = `
WITH doomed AS (
    SELECT payload->>'repo_id' AS repo_id, payload->>'entity_id' AS entity_id
    FROM fact_records
    WHERE fact_kind = 'content_entity' AND is_tombstone = FALSE
      AND payload->>'repo_id' <> '' AND payload->>'entity_id' <> ''
    GROUP BY 1, 2
    HAVING bool_or(generation_id = ANY($1::text[]))
       AND NOT bool_or(generation_id <> ALL($1::text[]))
)
DELETE FROM content_entities AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.entity_id = d.entity_id
`

const legacyPruneContentFilesForGenerationsQuery = `
WITH doomed AS (
    SELECT payload->>'repo_id' AS repo_id, payload->>'relative_path' AS relative_path
    FROM fact_records
    WHERE fact_kind = 'file' AND is_tombstone = FALSE
      AND payload->>'repo_id' <> '' AND payload->>'relative_path' <> ''
    GROUP BY 1, 2
    HAVING bool_or(generation_id = ANY($1::text[]))
       AND NOT bool_or(generation_id <> ALL($1::text[]))
)
DELETE FROM content_files AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.relative_path = d.relative_path
`

var legacyRetentionStatements = []retentionStatement{
	{name: "row_counts", sql: legacyGenerationRetentionRowCountsQuery},
	{name: "prune_refs", sql: legacyPruneContentFileReferencesForGenerationsQuery},
	{name: "prune_entities", sql: legacyPruneContentEntitiesForGenerationsQuery},
	{name: "prune_files", sql: legacyPruneContentFilesForGenerationsQuery},
}
