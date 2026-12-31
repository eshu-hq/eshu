// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// Savepoint around candidate selection (arbiter ruling arb-7127-3d-c, #7334
// fix 1). Row locks are released by a rollback to a savepoint, so every
// pass rolls the selection back and holds no lock while it prescreens,
// counts, and rechecks; the selected set is re-locked afterwards by the
// targeted lock. SET LOCAL work_mem is issued before the savepoint, so
// the rollback keeps it.
const (
	generationRetentionSavepointStatement         = "SAVEPOINT retention_selection"
	generationRetentionRollbackSavepointStatement = "ROLLBACK TO SAVEPOINT retention_selection"
)

// statements.TargetedCandidateLock is statements.TargetedCandidateLock
// in the retention/statements leaf; it re-checks this file's eligibility rules
// at lock time, and this file keeps the general candidate query it must stay
// in lockstep with.

// DeleteSharedProjectionIntentsForGenerationsQuery deletes the
// shared_projection_intents rows owned by the pruned generations.
const DeleteSharedProjectionIntentsForGenerationsQuery = `
DELETE FROM shared_projection_intents
WHERE generation_id = ANY($1::text[])
`

// DeleteSharedProjectionUnroutableIntentsForGenerationsQuery reaps the durable
// unroutable-intent records alongside the intents they describe (#5984). The
// table deliberately carries no foreign keys -- shared_projection_intents.scope_id
// can be ” on legacy rows, so an FK would reject the insert exactly when a
// malformed row is being recorded -- which means it does not cascade and needs
// this explicit delete to avoid outliving its generation.
const DeleteSharedProjectionUnroutableIntentsForGenerationsQuery = `
DELETE FROM shared_projection_unroutable_intents
WHERE generation_id = ANY($1::text[])
`

// deleteTerraformProviderDeclarationsForGenerationsQuery explicitly deletes
// superseded-generation rows from terraform_provider_declarations using
// terraform_provider_declarations_generation_idx (#12225).
const deleteTerraformProviderDeclarationsForGenerationsQuery = statements.DeleteTerraformProviderDeclarationsForGenerations

// deleteTerraformModuleDeclarationsForGenerationsQuery explicitly deletes
// superseded-generation rows from terraform_module_declarations using
// terraform_module_declarations_generation_idx (#12225).
const deleteTerraformModuleDeclarationsForGenerationsQuery = statements.DeleteTerraformModuleDeclarationsForGenerations

// PruneContentFileReferencesForGenerationsQuery deletes the content_file_references
// rows whose only live facts sit in the pruned generations (#7279). It reads
// the candidates' own file facts through the (scope_id, generation_id) index
// prefix and keeps a key when a NOT EXISTS probe of fact_records_file_key_idx
// finds a live fact in any generation outside $1, so its cost follows the batch
// and not fact_records. Without that index the probe would scan fact_records
// once per candidate key, the #6809 cliff, so the store refuses the cycle
// unless the index is valid.
const PruneContentFileReferencesForGenerationsQuery = `
WITH candidate_keys AS (
    SELECT DISTINCT fact.repo_id, fact.relative_path
    FROM scope_generations AS generation
    CROSS JOIN LATERAL (
        SELECT fact.payload->>'repo_id' AS repo_id,
               fact.payload->>'relative_path' AS relative_path
        FROM fact_records AS fact
        WHERE fact.scope_id = generation.scope_id
          AND fact.generation_id = generation.generation_id
          AND fact.fact_kind = 'file' AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'code'
          AND fact.payload->>'repo_id' <> '' AND fact.payload->>'relative_path' <> ''
        OFFSET 0
    ) AS fact
    WHERE generation.generation_id = ANY($1::text[])
),
doomed AS (
    SELECT candidate_key.repo_id, candidate_key.relative_path
    FROM candidate_keys AS candidate_key
    WHERE NOT EXISTS (
        SELECT 1
        FROM fact_records AS retained
        WHERE retained.fact_kind = 'file' AND retained.is_tombstone = FALSE
          AND retained.domain_family = 'code'
          AND retained.payload->>'repo_id' = candidate_key.repo_id
          AND retained.payload->>'relative_path' = candidate_key.relative_path
          AND retained.generation_id <> ALL($1::text[])
    )
)
DELETE FROM content_file_references AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.relative_path = d.relative_path
`

// PruneContentEntitiesForGenerationsQuery deletes the content_entities
// rows whose only live facts sit in the pruned generations (#7279). It reads
// the candidates' own content_entity facts through the (scope_id, generation_id) index
// prefix and keeps a key when a NOT EXISTS probe of fact_records_content_entity_key_idx
// finds a live fact in any generation outside $1, so its cost follows the batch
// and not fact_records. Without that index the probe would scan fact_records
// once per candidate key, the #6809 cliff, so the store refuses the cycle
// unless the index is valid.
const PruneContentEntitiesForGenerationsQuery = `
WITH candidate_keys AS (
    SELECT DISTINCT fact.repo_id, fact.entity_id
    FROM scope_generations AS generation
    CROSS JOIN LATERAL (
        SELECT fact.payload->>'repo_id' AS repo_id,
               fact.payload->>'entity_id' AS entity_id
        FROM fact_records AS fact
        WHERE fact.scope_id = generation.scope_id
          AND fact.generation_id = generation.generation_id
          AND fact.fact_kind = 'content_entity' AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'code'
          AND fact.payload->>'repo_id' <> '' AND fact.payload->>'entity_id' <> ''
        OFFSET 0
    ) AS fact
    WHERE generation.generation_id = ANY($1::text[])
),
doomed AS (
    SELECT candidate_key.repo_id, candidate_key.entity_id
    FROM candidate_keys AS candidate_key
    WHERE NOT EXISTS (
        SELECT 1
        FROM fact_records AS retained
        WHERE retained.fact_kind = 'content_entity' AND retained.is_tombstone = FALSE
          AND retained.domain_family = 'code'
          AND retained.payload->>'repo_id' = candidate_key.repo_id
          AND retained.payload->>'entity_id' = candidate_key.entity_id
          AND retained.generation_id <> ALL($1::text[])
    )
),
invalidated_coverage_summaries AS (
    DELETE FROM repository_content_coverage_summaries AS summary
    WHERE summary.repo_id IN (
        SELECT DISTINCT t.repo_id
        FROM content_entities AS t
        JOIN doomed AS d
          ON t.repo_id = d.repo_id AND t.entity_id = d.entity_id
    )
)
DELETE FROM content_entities AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.entity_id = d.entity_id
`

// PruneContentFilesForGenerationsQuery deletes the content_files
// rows whose only live facts sit in the pruned generations (#7279). It reads
// the candidates' own file facts through the (scope_id, generation_id) index
// prefix and keeps a key when a NOT EXISTS probe of fact_records_file_key_idx
// finds a live fact in any generation outside $1, so its cost follows the batch
// and not fact_records. Without that index the probe would scan fact_records
// once per candidate key, the #6809 cliff, so the store refuses the cycle
// unless the index is valid.
const PruneContentFilesForGenerationsQuery = `
WITH candidate_keys AS (
    SELECT DISTINCT fact.repo_id, fact.relative_path
    FROM scope_generations AS generation
    CROSS JOIN LATERAL (
        SELECT fact.payload->>'repo_id' AS repo_id,
               fact.payload->>'relative_path' AS relative_path
        FROM fact_records AS fact
        WHERE fact.scope_id = generation.scope_id
          AND fact.generation_id = generation.generation_id
          AND fact.fact_kind = 'file' AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'code'
          AND fact.payload->>'repo_id' <> '' AND fact.payload->>'relative_path' <> ''
        OFFSET 0
    ) AS fact
    WHERE generation.generation_id = ANY($1::text[])
),
doomed AS (
    SELECT candidate_key.repo_id, candidate_key.relative_path
    FROM candidate_keys AS candidate_key
    WHERE NOT EXISTS (
        SELECT 1
        FROM fact_records AS retained
        WHERE retained.fact_kind = 'file' AND retained.is_tombstone = FALSE
          AND retained.domain_family = 'code'
          AND retained.payload->>'repo_id' = candidate_key.repo_id
          AND retained.payload->>'relative_path' = candidate_key.relative_path
          AND retained.generation_id <> ALL($1::text[])
    )
),
invalidated_coverage_summaries AS (
    DELETE FROM repository_content_coverage_summaries AS summary
    WHERE summary.repo_id IN (
        SELECT DISTINCT t.repo_id
        FROM content_files AS t
        JOIN doomed AS d
          ON t.repo_id = d.repo_id AND t.relative_path = d.relative_path
    )
)
DELETE FROM content_files AS t
USING doomed AS d
WHERE t.repo_id = d.repo_id AND t.relative_path = d.relative_path
`

// LockPrunedGenerationWorkItemsQuery locks every fact_work_items row of the
// pruned generations in work_item_id COLLATE "C" order, as the last step
// before DeleteScopeGenerationsForRetentionQuery (#8261). That delete's FK
// cascade removes the same rows, but in its own scan order (heap order of a
// bitmap scan), so it could hold one row while waiting on another that the
// reducer claim sweep or a recovery or admin replay held, while those wait in
// C order on the row the cascade held: 40P01. Locking first in the order they
// share makes the cascade find every row already held. FOR UPDATE is the
// lock the cascade delete takes, so the delete never upgrades a lock. The
// relock holds the generation rows FOR UPDATE, so no work row of a pruned
// generation can be inserted between this lock and the delete.
//
// $1 generation ids.
const LockPrunedGenerationWorkItemsQuery = `
SELECT work.work_item_id
FROM fact_work_items AS work
WHERE work.generation_id = ANY($1::text[])
ORDER BY work.work_item_id COLLATE "C"
FOR UPDATE
`

// DeleteScopeGenerationsForRetentionQuery deletes the pruned generations'
// scope_generations rows. It runs only after pruneCandidates has removed
// every row that references those generations, including the search index
// terms and documents (terms foreign-key guard pins this order).
//
// $1 generation ids.
const DeleteScopeGenerationsForRetentionQuery = `
DELETE FROM scope_generations
WHERE generation_id = ANY($1::text[])
`

// KeyIndexesQuery returns the name of every retention key
// index that is not a valid, ready, non-unique two-column btree over the
// expected key expressions with the retention statements' partial predicate,
// plus each unusable key sidecar partition index (#7420, factkeys), plus the
// single-column generation indexes the generation-only probes rely on: the
// intents index (#10512, migration 292) behind the intents count arm and
// DELETE, the work-items index (#10525, migration 294) behind the fact_work_items count arm
// and pre-delete lock, and the supports index (#10880, migration 338) behind its count arm.
// Without one, its statements scan the table. It reads only pg_catalog, so it takes no lock on
// fact_records. to_regclass resolves names within current_schema(), as retention does.
// For fact_records key indexes, indrelid may be either fact_records itself (unpartitioned) or its
// attached fact_records_code child partition via pg_inherits (leaf-local indexes under #11944).
// A same-named index on a sibling partition is rejected: retention only queries
// code-family fact kinds ('file', 'content_entity'), so only the code partition's
// indexes keep the probes off a sequential scan once fact_records is partitioned. The pg_inherits arm still requires the parent link, so an unattached table that happens
// to be named fact_records_code does not satisfy it either.
const KeyIndexesQuery = `
WITH generation_retention_key_indexes(index_name, key_column, fact_kind) AS (
    VALUES
        ('fact_records_content_entity_key_idx', 'entity_id', 'content_entity'),
        ('fact_records_file_key_idx', 'relative_path', 'file')
)
SELECT expected.index_name
FROM generation_retention_key_indexes AS expected
WHERE NOT EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    WHERE index_state.indexrelid = to_regclass(format('%I.%I', current_schema(), expected.index_name))
      AND (
          index_state.indrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records'))
          OR EXISTS (
              SELECT 1
              FROM pg_inherits AS inh
              WHERE inh.inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records'))
                AND inh.inhrelid = index_state.indrelid
                AND inh.inhrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records_code'))
          )
      )
      AND access_method.amname = 'btree'
      AND index_state.indisvalid
      AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 2
      AND index_state.indnatts = 2
      AND pg_get_expr(index_state.indexprs, index_state.indrelid)
          = format('(payload ->> ''repo_id''::text), (payload ->> %L::text)', expected.key_column)
      AND pg_get_expr(index_state.indpred, index_state.indrelid)
          = format('((fact_kind = %L::text) AND (is_tombstone = false))', expected.fact_kind)
)
UNION ALL
SELECT expected.index_name
FROM (VALUES
    ('shared_projection_intents_generation_idx', 'shared_projection_intents'),
    ('fact_work_items_generation_idx', 'fact_work_items'),
    ('supply_chain_impact_finding_supports_generation_idx', 'supply_chain_impact_finding_supports')
) AS expected(index_name, table_name)
WHERE NOT EXISTS (
    SELECT 1
    FROM pg_index AS index_state
    JOIN pg_class AS index_relation ON index_relation.oid = index_state.indexrelid
    JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
    WHERE index_state.indexrelid = to_regclass(format('%I.%I', current_schema(), expected.index_name))
      AND index_state.indrelid = to_regclass(format('%I.%I', current_schema(), expected.table_name))
      AND access_method.amname = 'btree'
      AND index_state.indisvalid
      AND index_state.indisready
      AND NOT index_state.indisunique
      AND index_state.indnkeyatts = 1
      AND index_state.indnatts = 1
      AND index_state.indexprs IS NULL
      AND index_state.indpred IS NULL
      AND ARRAY(
          SELECT attribute.attname::text
          FROM unnest(index_state.indkey::int2[]) WITH ORDINALITY AS key(attnum, position)
          JOIN pg_attribute AS attribute
            ON attribute.attrelid = index_state.indrelid AND attribute.attnum = key.attnum
          ORDER BY key.position
      ) = ARRAY['generation_id']
)
UNION ALL
` + factkeys.UnavailablePartitionIndexesSQL

// ExecRowsAffected runs one retention statement and returns its affected row
// count.
func ExecRowsAffected(ctx context.Context, exec db.Executor, query string, args ...any) (int64, error) {
	result, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	return affected, nil
}
