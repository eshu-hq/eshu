// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package statements

// RowCountCacheSchemaSQL defines the per-generation retention row count cache
// table (#11937, migration 402). Keeping it free of foreign keys avoids KEY
// SHARE contention on scope_generations during cache writes; migration 403
// installs an AFTER DELETE statement trigger on scope_generations that reaps
// cache rows atomically when generations are pruned or cascade with their scope.
const RowCountCacheSchemaSQL = `
CREATE TABLE IF NOT EXISTS generation_retention_row_count_cache (
    generation_id TEXT NOT NULL,
    table_name    TEXT NOT NULL,
    row_count     BIGINT NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (generation_id, table_name)
);
`

// RowCountCacheMarkerRead identifies the cache lookup statement for test
// doubles and pg_stat_statements.
const RowCountCacheMarkerRead = "-- retention: row count cache read"

// RowCountCacheMarkerEnsureEpochs identifies the epoch-seed statement.
const RowCountCacheMarkerEnsureEpochs = "-- retention: row count cache ensure epochs"

// RowCountCacheMarkerUpsert identifies the epoch-fenced cache populate statement.
const RowCountCacheMarkerUpsert = "-- retention: row count cache upsert"

// RowCountCacheMarkerInvalidate identifies the single-generation invalidation
// statement run by chunk predrain and search-index pre-delete batches.
const RowCountCacheMarkerInvalidate = "-- retention: row count cache invalidate"

// RowCountCacheMarkerSetLockTimeout identifies the short lock_timeout setting
// applied inside the standalone best-effort cache-fill transaction.
const RowCountCacheMarkerSetLockTimeout = "-- retention: row count cache lock_timeout"

// RowCountCacheSetLockTimeoutQuery bounds both lock waits (100ms) and total
// statement time (200ms) server-side inside the standalone best-effort
// cache-fill transaction so Postgres aborts synchronously (55P03 / 57014) and
// the caller's Rollback releases FOR KEY SHARE on scope_generations before
// returning to relockRetentionSelection.
const RowCountCacheSetLockTimeoutQuery = RowCountCacheMarkerSetLockTimeout + `
SELECT set_config('lock_timeout', '100ms', true), set_config('statement_timeout', '200ms', true)
`

// RowCountCacheMarkerLiveContentFlags identifies the live file/entity fact flag
// probe run only for missed generations with fact_records > 0.
const RowCountCacheMarkerLiveContentFlags = "-- retention: row count cache live content fact flags"

// Sentinel table_name rows stored in generation_retention_row_count_cache.
const (
	// RowCountCacheEpochKey stores the per-generation monotonic invalidation
	// epoch. Mutators (predrainChunkBatch, search-index drain) bump this row
	// and delete all other rows for the generation in one statement; unlocked
	// cache populators fence on the observed epoch so a racing drain never
	// gets overwritten with stale pre-drain counts.
	RowCountCacheEpochKey = "__epoch"
	// RowCountCacheCompleteKey marks a complete set of cacheable owned table
	// counts for one terminal generation (absent cacheable tables have exact
	// count 0). Its row_count stores Queries.SchemaVersion (>= 2) so any change
	// to the derived cacheable arm set automatically misses stale entries and
	// recomputes.
	RowCountCacheCompleteKey = "__complete"
	// RowCountCacheLiveFileFactsKey stores the count of live file facts in
	// fact_records for the generation when > 0. When 0 across an entire batch,
	// doomed_files attribution is trivially zero with no fact_records scan.
	RowCountCacheLiveFileFactsKey = "__live_file_facts"
	// RowCountCacheLiveEntityFactsKey stores the count of live content_entity
	// facts in fact_records for the generation when > 0. When 0 across an
	// entire batch, doomed_entities attribution is trivially zero with no
	// fact_records scan.
	RowCountCacheLiveEntityFactsKey = "__live_entity_facts"
)

// ReadRowCountCacheQuery fetches cached per-generation counts and invalidation
// epochs for terminal (superseded or failed) candidates via the cache and
// scope_generations primary keys. $1 generation ids.
const ReadRowCountCacheQuery = RowCountCacheMarkerRead + `
SELECT cache.generation_id, cache.table_name, cache.row_count
FROM generation_retention_row_count_cache AS cache
JOIN scope_generations AS generation
  ON generation.generation_id = cache.generation_id
WHERE cache.generation_id = ANY($1::text[])
  AND generation.generation_id = ANY($1::text[])
  AND generation.status IN ('superseded', 'failed')
`

// EnsureRowCountCacheEpochsQuery seeds missing __epoch=0 rows for terminal
// generations in deterministic COLLATE "C" order before UpsertRowCountCacheQuery
// locks and checks them. Locking scope_generations FOR KEY SHARE SKIP LOCKED
// first prevents racing DELETE FROM scope_generations from leaving orphan cache
// rows behind and matches the trigger's scope_generations -> cache lock order.
// $1 generation ids, $2 updated_at.
const EnsureRowCountCacheEpochsQuery = RowCountCacheMarkerEnsureEpochs + `
WITH locked_gens AS MATERIALIZED (
    SELECT generation.generation_id
    FROM unnest($1::text[]) AS target(generation_id)
    JOIN scope_generations AS generation
      ON generation.generation_id = target.generation_id
    WHERE generation.status IN ('superseded', 'failed')
    ORDER BY generation.generation_id COLLATE "C"
    FOR KEY SHARE OF generation SKIP LOCKED
)
INSERT INTO generation_retention_row_count_cache (generation_id, table_name, row_count, updated_at)
SELECT generation_id, '` + RowCountCacheEpochKey + `', 0, $2::timestamptz
FROM locked_gens
ORDER BY generation_id COLLATE "C"
ON CONFLICT (generation_id, table_name) DO NOTHING
`

// UpsertRowCountCacheQuery atomically populates cached non-zero table counts
// plus sentinel markers for terminal generations whose scope_generations row
// is unlocked for delete (FOR KEY SHARE SKIP LOCKED) and whose __epoch row is
// unlocked (FOR UPDATE SKIP LOCKED) and still matches the epoch observed before
// the miss query ran. Acquiring scope_generations first in COLLATE "C" order
// and __epoch second in COLLATE "C" order matches migration 403's cleanup
// trigger and prevents both 40P01 deadlocks and post-delete orphan rows.
// $1 expected generation ids, $2 expected epochs, $3 row generation ids,
// $4 row table names, $5 row counts, $6 updated_at.
const UpsertRowCountCacheQuery = RowCountCacheMarkerUpsert + `
WITH expected(generation_id, expected_epoch) AS (
    SELECT t.generation_id, t.expected_epoch
    FROM unnest($1::text[], $2::bigint[]) AS t(generation_id, expected_epoch)
),
locked_gens AS MATERIALIZED (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    JOIN expected ON expected.generation_id = generation.generation_id
    WHERE generation.status IN ('superseded', 'failed')
    ORDER BY generation.generation_id COLLATE "C"
    FOR KEY SHARE OF generation SKIP LOCKED
),
locked_epochs AS MATERIALIZED (
    SELECT cache.generation_id, cache.row_count AS current_epoch
    FROM generation_retention_row_count_cache AS cache
    JOIN locked_gens ON locked_gens.generation_id = cache.generation_id
    WHERE cache.table_name = '` + RowCountCacheEpochKey + `'
    ORDER BY cache.generation_id COLLATE "C"
    FOR UPDATE OF cache SKIP LOCKED
),
admitted AS (
    SELECT locked.generation_id
    FROM locked_epochs AS locked
    JOIN expected ON expected.generation_id = locked.generation_id
    WHERE locked.current_epoch = expected.expected_epoch
),
incoming(generation_id, table_name, row_count) AS (
    SELECT t.generation_id, t.table_name, t.row_count
    FROM unnest($3::text[], $4::text[], $5::bigint[]) AS t(generation_id, table_name, row_count)
    JOIN admitted ON admitted.generation_id = t.generation_id
),
pruned AS (
    DELETE FROM generation_retention_row_count_cache AS existing
    USING admitted
    WHERE existing.generation_id = admitted.generation_id
      AND existing.table_name <> '` + RowCountCacheEpochKey + `'
      AND NOT EXISTS (
          SELECT 1 FROM incoming AS inc
          WHERE inc.generation_id = existing.generation_id
            AND inc.table_name = existing.table_name
      )
)
INSERT INTO generation_retention_row_count_cache (generation_id, table_name, row_count, updated_at)
SELECT generation_id, table_name, row_count, $6::timestamptz
FROM incoming
ORDER BY generation_id COLLATE "C", table_name COLLATE "C"
ON CONFLICT (generation_id, table_name) DO UPDATE
SET row_count = EXCLUDED.row_count,
    updated_at = EXCLUDED.updated_at
`

// InvalidateRowCountCacheQuery atomically increments the generation's __epoch
// counter and deletes every cached count row for that generation in one
// statement. Run inside any mutating pre-delete batch transaction (chunk
// predrain or search-index drain) whenever rows are deleted. Fencing on
// scope_generations FOR KEY SHARE first prevents orphan __epoch inserts for
// already-deleted generations while waiting briefly for transient candidate
// savepoint locks (or yielding cleanly via the caller's SET LOCAL lock_timeout
// if a real prune holds the generation FOR UPDATE), matching the global
// scope_generations -> cache.__epoch -> cache.* lock hierarchy. $1 generation_id.
const InvalidateRowCountCacheQuery = RowCountCacheMarkerInvalidate + `
WITH existing_gen AS MATERIALIZED (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.generation_id = $1
    FOR KEY SHARE OF generation
),
bumped AS (
    INSERT INTO generation_retention_row_count_cache (generation_id, table_name, row_count, updated_at)
    SELECT existing_gen.generation_id, '` + RowCountCacheEpochKey + `', 1, clock_timestamp()
    FROM existing_gen
    ON CONFLICT (generation_id, table_name) DO UPDATE
    SET row_count = generation_retention_row_count_cache.row_count + 1,
        updated_at = EXCLUDED.updated_at
    RETURNING generation_id
)
DELETE FROM generation_retention_row_count_cache AS cache
USING bumped
WHERE cache.generation_id = bumped.generation_id
  AND cache.table_name <> '` + RowCountCacheEpochKey + `'
`

// LiveContentFactFlagsQuery counts live non-tombstone file and content_entity
// facts per generation for missed generations that still hold fact_records rows.
// $1 generation ids.
const LiveContentFactFlagsQuery = RowCountCacheMarkerLiveContentFlags + `
SELECT generation.generation_id,
       COUNT(*) FILTER (
           WHERE fact.fact_kind = 'file'
             AND fact.payload->>'repo_id' <> ''
             AND fact.payload->>'relative_path' <> ''
       ) AS live_file_facts,
       COUNT(*) FILTER (
           WHERE fact.fact_kind = 'content_entity'
             AND fact.payload->>'repo_id' <> ''
             AND fact.payload->>'entity_id' <> ''
       ) AS live_entity_facts
FROM unnest($1::text[]) AS candidate(generation_id)
JOIN scope_generations AS generation
  ON generation.generation_id = candidate.generation_id
JOIN fact_records AS fact
  ON fact.scope_id = generation.scope_id
 AND fact.generation_id = generation.generation_id
WHERE fact.fact_kind IN ('file', 'content_entity')
  AND fact.is_tombstone = FALSE
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
GROUP BY generation.generation_id
`
