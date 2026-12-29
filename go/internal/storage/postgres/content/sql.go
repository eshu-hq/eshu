// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import "strings"

// Batch-size and column-count constants for the content writer's multi-row
// INSERT statements. The product must stay under the Postgres 65535
// parameter limit: 500 file rows × 12 columns = 6000 params; 300 entity
// rows × 16 columns = 4800 params; both comfortable.
// ContentEntityBatchSize exposes contentEntityBatchSize for sibling-package
// benchmark proofs that mirror the shipped entity upsert batch width.
const ContentEntityBatchSize = contentEntityBatchSize

const (
	contentFileBatchSize    = 500
	columnsPerContentFile   = 12
	contentEntityBatchSize  = 300 // 16 columns × 300 = 4800 params, under 65535
	columnsPerContentEntity = 16
	columnsPerRepositoryRef = 7
)

// upsertContentFileConflictClause is the one ON CONFLICT clause shared by the
// single-row and batch file upserts, so the update list and its guard cannot
// drift between the two shapes (TestUpsertContentFileConflictClauseLockstep
// fails when they do).
//
// The WHERE guard skips the update when the stored row already equals the
// incoming one in every column except indexed_at (#8915). Postgres otherwise
// writes a new row version for an identical re-upsert: every index entry,
// including the two large trigram GIN indexes, is inserted again and the row
// is logged, so an unchanged findings-heavy replay wrote tens of MiB of WAL per
// 50-row batch (#8915). The
// row compare is NULL-safe (IS DISTINCT FROM), and content is compared on its
// own so an edit that kept its content_hash still writes.
//
// indexed_at is deliberately not compared: it moves on every write, so
// comparing it would stop the guard from ever skipping. A skipped row keeps
// its old indexed_at. A metadata-only rewrite keeps it too (#8950, always on
// since #8942: every batch takes the two-statement path), so there it means
// "when this row was last written with a change beyond commit_sha and
// generation_id lineage", not "when it was last replayed". Only a row the
// guarded upsert itself writes moves indexed_at: a lineage-only replay moves
// it only through a batch whose pre-read failed, which keeps the legacy
// single statement.
//
// A skipped row writes nothing, but the statement still locks it and still
// fires the statement-level triggers. The migration-138 secret-line and
// migration-186 version-fence UPDATE triggers are statement-level, so they fire
// with an empty transition table when every row is skipped: they stage no
// repository and derive no secret line, which is correct because no indexed
// column changed. Callers must not read RowsAffected from these statements as
// "files written".
//
// A (repo_id, relative_path) key may appear once per multi-row upsert. Postgres
// rejects a second copy of a key ("cannot affect row a second time"), but the
// guard alone would accept a duplicate over a stored row that the first copy
// leaves unchanged and let a differing second copy win silently, so
// upsertContentFileBatch rejects the duplicate pair before any statement runs.
// The same path under two repositories is two rows and is accepted.
const upsertContentFileConflictClause = `
ON CONFLICT (repo_id, relative_path) DO UPDATE
SET commit_sha = EXCLUDED.commit_sha,
    content = EXCLUDED.content,
    content_hash = EXCLUDED.content_hash,
    line_count = EXCLUDED.line_count,
    language = EXCLUDED.language,
    artifact_type = EXCLUDED.artifact_type,
    template_dialect = EXCLUDED.template_dialect,
    iac_relevant = EXCLUDED.iac_relevant,
    indexed_at = EXCLUDED.indexed_at,
    generation_id = EXCLUDED.generation_id
WHERE (
    content_files.commit_sha, content_files.content_hash, content_files.line_count,
    content_files.language, content_files.artifact_type, content_files.template_dialect,
    content_files.iac_relevant, content_files.generation_id
) IS DISTINCT FROM (
    EXCLUDED.commit_sha, EXCLUDED.content_hash, EXCLUDED.line_count,
    EXCLUDED.language, EXCLUDED.artifact_type, EXCLUDED.template_dialect,
    EXCLUDED.iac_relevant, EXCLUDED.generation_id
)
   OR content_files.content IS DISTINCT FROM EXCLUDED.content
`

// upsertContentFileQuery is the single-row upsert used by callers that
// write one file at a time (not the batched path). Kept alongside the
// batch prefix/suffix so the conflict update list cannot drift between
// the two shapes. generation_id is the writing generation (#7760): readers
// that pin content to the active generation fail safe on it.
const upsertContentFileQuery = `
INSERT INTO content_files (
    repo_id, relative_path, commit_sha, content, content_hash,
    line_count, language, artifact_type, template_dialect,
    iac_relevant, indexed_at, generation_id
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
)
` + upsertContentFileConflictClause

// upsertContentFileBatchPrefix and upsertContentFileBatchSuffix bracket
// the per-row VALUES list assembled by upsertContentFileBatch; keeping
// the column list and ON CONFLICT clause in one place prevents drift
// between the single-row and multi-row write paths.
const upsertContentFileBatchPrefix = `INSERT INTO content_files (
    repo_id, relative_path, commit_sha, content, content_hash,
    line_count, language, artifact_type, template_dialect,
    iac_relevant, indexed_at, generation_id
) VALUES `

const upsertContentFileBatchSuffix = upsertContentFileConflictClause

// contentFileTagParam is the single blank-to-NULL rule for the
// content_files generation tag (#7760). Both write paths (the batched
// ContentWriter path and the single-row ContentStore path) bind through
// it: a blank writing generation stores NULL, not an empty string. Both
// read dirty (fail-safe), but only NULL stays eligible for the
// migration-169 backfill guard.
func contentFileTagParam(generationID string) any {
	if strings.TrimSpace(generationID) == "" {
		return nil
	}
	return generationID
}

// deleteContentFileQuery removes one file row for a tombstoned record.
// The matching content_file_references rows are removed separately via
// deleteContentReferencePathsBatch before the file delete fires.
const deleteContentFileQuery = `
DELETE FROM content_files
WHERE repo_id = $1
  AND relative_path = $2
`

// deleteContentEntityQuery removes every entity row attached to one file
// path when the projector reports the file as deleted; deleteContentEntityByIDQuery
// removes a single entity_id when the projector marks one entity tombstoned.
const deleteContentEntityQuery = `
DELETE FROM content_entities
WHERE repo_id = $1
  AND relative_path = $2
`

// upsertContentEntityQuery and the matching batch prefix/suffix below
// share one ON CONFLICT clause keyed on entity_id. Callers must
// deduplicate by entity_id before invoking the batched path; see
// deduplicateEntityRows in content_writer_batch.go.
const upsertContentEntityQuery = `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, start_byte, end_byte, language,
    artifact_type, template_dialect, iac_relevant,
    source_cache, metadata, indexed_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13,
    $14, $15::jsonb, $16
)
ON CONFLICT (entity_id) DO UPDATE
SET repo_id = EXCLUDED.repo_id,
    relative_path = EXCLUDED.relative_path,
    entity_type = EXCLUDED.entity_type,
    entity_name = EXCLUDED.entity_name,
    start_line = EXCLUDED.start_line,
    end_line = EXCLUDED.end_line,
    start_byte = EXCLUDED.start_byte,
    end_byte = EXCLUDED.end_byte,
    language = EXCLUDED.language,
    artifact_type = EXCLUDED.artifact_type,
    template_dialect = EXCLUDED.template_dialect,
    iac_relevant = EXCLUDED.iac_relevant,
    source_cache = EXCLUDED.source_cache,
    metadata = EXCLUDED.metadata,
    indexed_at = EXCLUDED.indexed_at
`

// UpsertContentEntityBatchPrefix exposes upsertContentEntityBatchPrefix for
// sibling-package benchmark proofs comparing against the shipped batch SQL.
const UpsertContentEntityBatchPrefix = upsertContentEntityBatchPrefix

// UpsertContentEntityBatchSuffix exposes upsertContentEntityBatchSuffix for
// sibling-package benchmark proofs comparing against the shipped batch SQL.
const UpsertContentEntityBatchSuffix = upsertContentEntityBatchSuffix

const upsertContentEntityBatchPrefix = `INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, start_byte, end_byte, language,
    artifact_type, template_dialect, iac_relevant,
    source_cache, metadata, indexed_at
) VALUES `

const upsertContentEntityBatchSuffix = `
ON CONFLICT (entity_id) DO UPDATE
SET repo_id = EXCLUDED.repo_id,
    relative_path = EXCLUDED.relative_path,
    entity_type = EXCLUDED.entity_type,
    entity_name = EXCLUDED.entity_name,
    start_line = EXCLUDED.start_line,
    end_line = EXCLUDED.end_line,
    start_byte = EXCLUDED.start_byte,
    end_byte = EXCLUDED.end_byte,
    language = EXCLUDED.language,
    artifact_type = EXCLUDED.artifact_type,
    template_dialect = EXCLUDED.template_dialect,
    iac_relevant = EXCLUDED.iac_relevant,
    source_cache = EXCLUDED.source_cache,
    metadata = EXCLUDED.metadata,
    indexed_at = EXCLUDED.indexed_at
`

const deleteContentEntityByIDQuery = `
DELETE FROM content_entities
WHERE repo_id = $1
  AND entity_id = $2
`

// upsertFingerprintBatchPrefix/Suffix persist one code_function_fingerprint
// row per fingerprinted function entity (#6835). Callers must deduplicate by
// entity_id before invoking the batched path (entityUpserts already are, via
// deduplicateEntityRows, and fingerprint rows inherit that dedup).
const upsertFingerprintBatchPrefix = `INSERT INTO code_function_fingerprint (
    entity_id, repo_id, fp_exact, fp_renamed, sketch, shingles, token_count, indexed_at
) VALUES `

const upsertFingerprintBatchSuffix = `
ON CONFLICT (entity_id) DO UPDATE
SET repo_id = EXCLUDED.repo_id,
    fp_exact = EXCLUDED.fp_exact,
    fp_renamed = EXCLUDED.fp_renamed,
    sketch = EXCLUDED.sketch,
    shingles = EXCLUDED.shingles,
    token_count = EXCLUDED.token_count,
    indexed_at = EXCLUDED.indexed_at
`

// upsertFingerprintBandBatchPrefix/Suffix persist one code_fingerprint_band
// row per (entity, LSH band). The primary key covers the full row, so
// re-upserts are DO NOTHING; the #6837 band self-join joins on
// (repo_id, band_no, band_hash), and which index serves it depends on table
// state and plan mode (see listCodeDriftedPairsQuery and #7254).
const upsertFingerprintBandBatchPrefix = `INSERT INTO code_fingerprint_band (
    repo_id, band_no, band_hash, entity_id
) VALUES `

const upsertFingerprintBandBatchSuffix = `
ON CONFLICT DO NOTHING
`

// deleteFingerprintBandsForEntitiesSQL removes every code_fingerprint_band
// row for the given (repo, entity) set. upsertFingerprintBatches runs it for
// the freshly upserted entities before inserting their new bands: band rows
// are a pure function of the persisted sketch, so a re-fingerprinted entity
// must shed its prior bands first or edited functions accumulate orphan
// bands (false LSH candidates for #6837).
//
// The seek on (repo_id, entity_id) is code_fingerprint_band_entity_idx
// (migration 151, #7254). The primary key holds entity_id only as its fourth
// column, so without that index a generic plan read the whole repository
// range and filtered it.
const deleteFingerprintBandsForEntitiesSQL = `
DELETE FROM code_fingerprint_band
WHERE repo_id = $1
  AND entity_id = ANY($2::text[])
`

// deleteWithdrawnFingerprintSQL deletes code_function_fingerprint rows for
// the given entity ids; reapStaleFingerprints reuses it for stale ids. Its
// first caller is entities rewritten in this Write call without fingerprint
// keys: the entity survives in content_entities (body edited below the token floor, file
// gained a parse error, tier change), so the stale-entity reap below cannot
// converge them. Without this delete the #6836 grouping path would keep
// reading the withdrawn exact hash as current truth. Band rows for the same
// entities go through deleteFingerprintBandsForEntitiesSQL.
const deleteWithdrawnFingerprintSQL = `
DELETE FROM code_function_fingerprint
WHERE repo_id = $1
  AND entity_id = ANY($2::text[])
`

// staleFingerprintEntityIDsSQL lists the entity ids that still own
// code_function_fingerprint rows for the repo but no longer have a
// content_entities row in it: exactly the rows the stale-entity reap must
// delete. It runs after the entity upsert+reap in the same Write call, so
// tombstoned, churned, and path-reaped entities all converge here.
//
// It is a set difference, not an anti-join, on purpose (#7230). Bootstrap
// grows these tables from empty, so a repository is routinely reaped while
// the last ANALYZE never saw it; the planner then estimates one row on both
// sides, and the former NOT EXISTS delete ran as a nested loop that rescanned
// the repository's entities once per side-table row (230-1,735 s per
// repository on the reference host). EXCEPT has no join to plan: each input is read once into a
// HashSetOp (holding only the distinct fingerprint ids) or a sorted SetOp
// that spills, whatever the statistics say. Per-table reads, not one
// UNION ALL, keep the column statistics visible to the planner so fresh
// statistics still choose the hashed form.
const staleFingerprintEntityIDsSQL = `
SELECT fp.entity_id FROM code_function_fingerprint fp WHERE fp.repo_id = $1
EXCEPT
SELECT ce.entity_id FROM content_entities ce WHERE ce.repo_id = $1
`

// staleFingerprintBandEntityIDsSQL is the code_fingerprint_band counterpart
// of staleFingerprintEntityIDsSQL. It reads band rows directly rather than
// through code_function_fingerprint, so orphan bands whose fp row is already
// gone still converge.
// StaleFingerprintEntityIDsSQL exposes staleFingerprintEntityIDsSQL for
// sibling-package test fakes that route canned responses by statement text.
const StaleFingerprintEntityIDsSQL = staleFingerprintEntityIDsSQL

// StaleFingerprintBandEntityIDsSQL exposes staleFingerprintBandEntityIDsSQL
// for sibling-package test fakes that route canned responses by statement text.
const StaleFingerprintBandEntityIDsSQL = staleFingerprintBandEntityIDsSQL

const staleFingerprintBandEntityIDsSQL = `
SELECT band.entity_id FROM code_fingerprint_band band WHERE band.repo_id = $1
EXCEPT
SELECT ce.entity_id FROM content_entities ce WHERE ce.repo_id = $1
`

// deleteStaleFingerprintBandsSQL deletes the band rows of the stale entity
// ids staleFingerprintBandEntityIDsSQL returned. The COALESCE keeps the IN at
// a filter, so it runs as one hashed SubPlan over the id chunk probed once per
// band row of the repository; without it the IN is pulled up into a join the
// planner may nest-loop again. deleteFingerprintBandsForEntitiesSQL is not
// reused here: before migration 151 (#7254) its entity_id = ANY($2) matched
// only the fourth primary-key column, and a generic plan turned it into one
// repository-range index descent per array element (18.9 s for one 500-id
// chunk in the #7230 shim). code_fingerprint_band_entity_idx now serves that
// statement; this hashed form is kept as shipped in #7230 and was not
// re-decided.
const deleteStaleFingerprintBandsSQL = `
DELETE FROM code_fingerprint_band band
WHERE band.repo_id = $1
  AND COALESCE(band.entity_id IN (SELECT unnest($2::text[])), FALSE)
`

const deleteRepositoryRefsQuery = `
DELETE FROM repository_refs
WHERE repo_id = $1
`

const upsertRepositoryRefBatchPrefix = `INSERT INTO repository_refs (
    repo_id, ref_kind, name, head_sha, is_default, observed_at, indexed_at
) VALUES `

const upsertRepositoryRefBatchSuffix = `
ON CONFLICT (repo_id, ref_kind, name) DO UPDATE
SET head_sha = EXCLUDED.head_sha,
    is_default = EXCLUDED.is_default,
    observed_at = EXCLUDED.observed_at,
    indexed_at = EXCLUDED.indexed_at
`

// upsertRepositoryContentCoverageSummaryQuery recomputes and upserts the
// single per-repository rollup row in repository_content_coverage_summaries
// from the committed content_files and content_entities rows (#12420).
const upsertRepositoryContentCoverageSummaryQuery = `
WITH file_langs AS (
    SELECT
        coalesce(language, 'unknown') AS language,
        count(*)::bigint AS file_count,
        max(indexed_at) AS max_indexed_at
    FROM content_files
    WHERE repo_id = $1
    GROUP BY coalesce(language, 'unknown')
),
file_totals AS (
    SELECT
        coalesce(sum(file_count), 0)::bigint AS file_count,
        max(max_indexed_at) AS file_indexed_at,
        coalesce(
            jsonb_agg(
                jsonb_build_object('language', language, 'file_count', file_count)
                ORDER BY file_count DESC, language ASC
            ),
            '[]'::jsonb
        ) AS languages
    FROM file_langs
),
entity_types AS (
    SELECT
        entity_type,
        count(*)::bigint AS entity_count,
        max(indexed_at) AS max_indexed_at
    FROM content_entities
    WHERE repo_id = $1
    GROUP BY entity_type
),
entity_totals AS (
    SELECT
        coalesce(sum(entity_count), 0)::bigint AS entity_count,
        max(max_indexed_at) AS entity_indexed_at,
        coalesce(
            jsonb_agg(
                jsonb_build_object('entity_type', entity_type, 'count', entity_count)
                ORDER BY entity_count DESC, entity_type ASC
            ),
            '[]'::jsonb
        ) AS entity_types
    FROM entity_types
)
INSERT INTO repository_content_coverage_summaries (
    repo_id,
    file_count,
    entity_count,
    file_indexed_at,
    entity_indexed_at,
    languages,
    entity_types,
    updated_at
)
SELECT
    $1,
    ft.file_count,
    et.entity_count,
    ft.file_indexed_at,
    et.entity_indexed_at,
    ft.languages,
    et.entity_types,
    $2
FROM file_totals ft
CROSS JOIN entity_totals et
ON CONFLICT (repo_id) DO UPDATE SET
    file_count = EXCLUDED.file_count,
    entity_count = EXCLUDED.entity_count,
    file_indexed_at = EXCLUDED.file_indexed_at,
    entity_indexed_at = EXCLUDED.entity_indexed_at,
    languages = EXCLUDED.languages,
    entity_types = EXCLUDED.entity_types,
    updated_at = EXCLUDED.updated_at
`
