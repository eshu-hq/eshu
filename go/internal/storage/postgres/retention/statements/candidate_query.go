// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package statements

// CandidateQuery selects up to BatchGenerationLimit prunable generations across
// every scope, oldest-first, and locks their owning scopes (#7334, #7472,
// #7802, #7981, #11936, #12049). Four per-class eligibility policies share one
// candidate pass while preserving live_work (including pending rows for the
// failed class only), uncovered_writer, delta_base, active_generation_id, and
// scope_kind <> 'synthetic' exclusions:
//
//   - failed: (status = 'failed' OR (status = 'superseded' AND
//     payload->>'retention_predrain_fenced' = 'true')) AND activated_at IS NULL
//     AND ingested_at < $7 (includes failed generations durably fenced to
//     superseded with superseded_at = ingested_at before their first chunk
//     predrain delete so a rolled-back release can still prune them)
//   - deactivated: active_generation_id IS NULL, superseded_at < $6 (or < $4),
//     keeping 0 superseded generations
//   - vuln_intel: active scope with scope_kind = 'vulnerability_intelligence',
//     rank > $5 (or same-SHA witness) when superseded_at < $1, or < $4
//   - general: all other active scopes, rank > $2 (or same-SHA witness) when
//     superseded_at < $1, or < $4
//
// Parameters:
//
//   - $1 soft cutoff (now - MaxSupersededAge)
//   - $2 general active min superseded generations
//   - $3 batch/lock-set limit (each leg separately)
//   - $4 hard-ceiling cutoff (now - HardMaxSupersededAge)
//   - $5 vulnerability_intelligence active min superseded generations
//   - $6 deactivated scope grace cutoff (now - DeactivatedMaxSupersededAge)
//   - $7 failed generation grace cutoff (now - FailedMaxAge)
const CandidateQuery = `
WITH ranked_superseded_generations AS (
    SELECT
        generation.scope_id,
        generation.generation_id,
        generation.status,
        CASE
            WHEN generation.status = 'superseded'
                 AND generation.superseded_at IS NOT NULL
                 AND NOT (generation.activated_at IS NULL
                          AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true')
            THEN generation.superseded_at
            ELSE generation.ingested_at
        END AS superseded_at,
        (generation.activated_at IS NULL
         AND (generation.status = 'failed'
              OR (generation.status = 'superseded'
                  AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true'))) AS is_failed_class,
        generation.observed_at,
        generation.ingested_at,
        generation.projection_write_started_at,
        generation.activated_at,
        COALESCE(generation.source_commit_sha, '') AS source_commit_sha,
        generation.is_delta,
        COALESCE(generation.freshness_hint, '') AS freshness_hint,
        CASE
            WHEN generation.status = 'superseded'
                 AND generation.superseded_at IS NOT NULL
                 AND NOT (generation.activated_at IS NULL
                          AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true')
            THEN ROW_NUMBER() OVER (PARTITION BY generation.scope_id, (generation.status = 'superseded' AND generation.superseded_at IS NOT NULL AND NOT (generation.activated_at IS NULL AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true')) ORDER BY generation.superseded_at DESC, generation.generation_id DESC)
            ELSE NULL
        END AS superseded_rank
    FROM scope_generations AS generation
    WHERE (generation.status = 'superseded' AND generation.superseded_at IS NOT NULL)
       OR (generation.status = 'failed' AND generation.activated_at IS NULL)
),
last_activated_full_write AS MATERIALIZED (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        generation.projection_write_started_at AS full_write_started_at
    FROM scope_generations AS generation
    WHERE generation.is_delta = false
      AND generation.activated_at IS NOT NULL
    ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
),
delta_base AS (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        generation.generation_id AS base_generation_id,
        generation.ingested_at AS base_ingested_at,
        generation.activated_at AS base_activated_at
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    JOIN scope_generations AS active
      ON active.generation_id = scope.active_generation_id
    WHERE active.is_delta = true
      AND generation.is_delta = false
      AND generation.activated_at IS NOT NULL
      AND (
          COALESCE(NULLIF(BTRIM(active.delta_union_base_commit_sha), ''), NULLIF(BTRIM(active.delta_baseline_commit_sha), ''), '') = ''
          OR generation.source_commit_sha = COALESCE(NULLIF(BTRIM(active.delta_union_base_commit_sha), ''), NULLIF(BTRIM(active.delta_baseline_commit_sha), ''))
      )
    ORDER BY generation.scope_id, (generation.status IN ('active', 'completed')) DESC, generation.ingested_at DESC, generation.generation_id DESC
),
live_work AS MATERIALIZED (
    SELECT
        work.generation_id,
        bool_or(work.status IN ('claimed', 'running', 'retrying')) AS has_active_work
    FROM fact_work_items AS work
    WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')
    GROUP BY work.generation_id
),
eligible AS MATERIALIZED (
    SELECT ranked.scope_id, ranked.generation_id, scope.scope_kind, ranked.superseded_at, ranked.observed_at,
        ranked.source_commit_sha, ranked.is_delta, ranked.freshness_hint,
        CASE
            WHEN ranked.is_failed_class THEN 'failed'
            WHEN scope.active_generation_id IS NULL THEN 'deactivated'
            WHEN scope.scope_kind = 'vulnerability_intelligence' THEN 'vuln_intel'
            ELSE 'general'
        END AS retention_class,
        COALESCE(last_full.full_write_started_at, '-infinity'::timestamptz) AS full_write_started_at,
        (ranked.projection_write_started_at IS NOT NULL
         AND ranked.activated_at IS NULL
         AND ranked.projection_write_started_at > COALESCE(last_full.full_write_started_at, '-infinity'::timestamptz)) AS uncovered,
        (base.base_generation_id IS NOT NULL
         AND (ranked.generation_id = base.base_generation_id
              OR (ranked.ingested_at, ranked.generation_id) > (base.base_ingested_at, base.base_generation_id)
              OR (ranked.activated_at IS NOT NULL AND ranked.activated_at >= base.base_activated_at))) AS delta_protected
    FROM ranked_superseded_generations AS ranked
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = ranked.scope_id
    LEFT JOIN last_activated_full_write AS last_full
      ON last_full.scope_id = ranked.scope_id
    LEFT JOIN delta_base AS base
      ON base.scope_id = ranked.scope_id
    -- #10566: the synthetic slot scope is never a prune candidate, so a hand-superseded genesis fails safe.
    WHERE ranked.generation_id IS DISTINCT FROM scope.active_generation_id AND scope.scope_kind <> 'synthetic'
      AND (
          (ranked.is_failed_class AND ranked.ingested_at < $7)
          OR (NOT ranked.is_failed_class AND ranked.status = 'superseded' AND (
              (scope.active_generation_id IS NULL AND (ranked.superseded_at < $6 OR ranked.superseded_at < $4))
              OR (scope.active_generation_id IS NOT NULL AND (
                  (ranked.superseded_at < $1 AND (
                      (scope.scope_kind <> 'vulnerability_intelligence' AND ranked.superseded_rank > $2)
                      OR (scope.scope_kind = 'vulnerability_intelligence' AND ranked.superseded_rank > $5)
                      OR (
                          ranked.source_commit_sha <> ''
                          AND EXISTS (
                              SELECT 1 FROM scope_generations AS newer
                              WHERE newer.scope_id = ranked.scope_id
                                AND newer.generation_id <> ranked.generation_id
                                AND newer.source_commit_sha = ranked.source_commit_sha
                                AND newer.is_delta = ranked.is_delta
                                AND COALESCE(newer.freshness_hint, '') = ranked.freshness_hint
                                AND (newer.generation_id = scope.active_generation_id
                                     OR (newer.status = 'superseded' AND newer.superseded_at IS NOT NULL
                                         AND NOT (newer.activated_at IS NULL
                                                  AND COALESCE(newer.payload->>'retention_predrain_fenced', '') = 'true')
                                         AND (newer.superseded_at, newer.generation_id) > (ranked.superseded_at, ranked.generation_id)))
                          )
                      )
                  )) OR ranked.superseded_at < $4
              ))
          ))
      )
      AND NOT EXISTS (
          SELECT 1
          FROM live_work
          WHERE live_work.generation_id = ranked.generation_id
            AND (live_work.has_active_work OR ranked.status = 'failed')
      )
),
eligible_scopes AS (
    SELECT eligible.scope_id, min(eligible.superseded_at) AS oldest_superseded_at
    FROM eligible
    WHERE NOT eligible.uncovered
      AND NOT eligible.delta_protected
    GROUP BY eligible.scope_id
),
locked_scopes AS (
    SELECT scope.scope_id
    FROM ingestion_scopes AS scope
    JOIN eligible_scopes ON eligible_scopes.scope_id = scope.scope_id
    ORDER BY eligible_scopes.oldest_superseded_at ASC, scope.scope_id ASC
    LIMIT $3
    FOR UPDATE OF scope SKIP LOCKED
),
prunable_generations AS (
    SELECT eligible.*
    FROM eligible
    JOIN locked_scopes AS locked_scope
      ON locked_scope.scope_id = eligible.scope_id
    WHERE NOT eligible.uncovered
      AND NOT eligible.delta_protected
    ORDER BY eligible.superseded_at ASC, eligible.generation_id ASC
    LIMIT $3
),
reported_uncovered_writers AS (
    SELECT eligible.scope_id, eligible.generation_id, eligible.scope_kind, eligible.superseded_at, eligible.observed_at,
        eligible.source_commit_sha, eligible.is_delta, eligible.freshness_hint, eligible.retention_class
    FROM eligible
    WHERE eligible.uncovered
    ORDER BY eligible.superseded_at ASC, eligible.generation_id ASC
    LIMIT $3
),
reported_delta_bases AS (
    SELECT eligible.scope_id, eligible.generation_id, eligible.scope_kind, eligible.superseded_at, eligible.observed_at,
        eligible.source_commit_sha, eligible.is_delta, eligible.freshness_hint, eligible.retention_class
    FROM eligible
    WHERE eligible.delta_protected
      AND NOT eligible.uncovered
    ORDER BY eligible.superseded_at ASC, eligible.generation_id ASC
    LIMIT $3
),
locked_prunable AS (
    SELECT
        candidate.scope_id,
        candidate.generation_id,
        candidate.scope_kind,
        candidate.superseded_at,
        candidate.observed_at,
        candidate.source_commit_sha,
        candidate.is_delta,
        candidate.freshness_hint,
        candidate.retention_class
    FROM prunable_generations AS candidate
    JOIN scope_generations AS generation
      ON generation.generation_id = candidate.generation_id
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = candidate.scope_id
    WHERE (
        (candidate.retention_class <> 'failed'
         AND generation.status = 'superseded'
         AND generation.superseded_at = candidate.superseded_at
         AND NOT (generation.activated_at IS NULL
                  AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true')
         AND (candidate.retention_class <> 'deactivated' OR scope.active_generation_id IS NULL))
        OR (candidate.retention_class = 'failed'
            AND generation.activated_at IS NULL
            AND (generation.status = 'failed'
                 OR (generation.status = 'superseded'
                     AND COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true'))
            AND generation.ingested_at = candidate.superseded_at)
    )
      AND candidate.generation_id IS DISTINCT FROM scope.active_generation_id
      AND NOT (
          generation.projection_write_started_at IS NOT NULL
          AND generation.activated_at IS NULL
          AND generation.projection_write_started_at > candidate.full_write_started_at
      )
    FOR UPDATE OF generation, scope SKIP LOCKED
)
SELECT
    locked.scope_id,
    locked.generation_id,
    locked.scope_kind,
    locked.superseded_at,
    locked.observed_at,
    false AS uncovered,
    locked.source_commit_sha,
    locked.is_delta,
    locked.freshness_hint,
    false AS delta_protected,
    locked.retention_class
FROM locked_prunable AS locked
UNION ALL
SELECT
    reported.scope_id,
    reported.generation_id,
    reported.scope_kind,
    reported.superseded_at,
    reported.observed_at,
    true AS uncovered,
    reported.source_commit_sha,
    reported.is_delta,
    reported.freshness_hint,
    false AS delta_protected,
    reported.retention_class
FROM reported_uncovered_writers AS reported
UNION ALL
SELECT
    reported.scope_id,
    reported.generation_id,
    reported.scope_kind,
    reported.superseded_at,
    reported.observed_at,
    false AS uncovered,
    reported.source_commit_sha,
    reported.is_delta,
    reported.freshness_hint,
    true AS delta_protected,
    reported.retention_class
FROM reported_delta_bases AS reported
`

// PrescreenOwnRows counts own fact_records and supply_chain_impact_finding_supports
// rows per candidate generation (#7334 fix 2, #11936): the pre-screen runs
// unlocked right after the selection's savepoint rollback, before the
// heavyweight row count, and drives pre-Begin chunk predrain so post-358
// generations (whose findings live in supports rather than fact_records)
// predrain cleanly without holding the narrow scope lock. Fact counts follow
// the (scope_id, generation_id) index prefix; support counts probe
// supply_chain_impact_finding_supports_generation_idx via ANY($1::text[]).
//
// $1 generation ids.
const PrescreenOwnRows = `-- retention: own-fact pre-screen
WITH candidates AS (
    SELECT unnest($1::text[]) AS generation_id
),
fact_counts AS (
    SELECT candidate.generation_id, COUNT(row.fact_id) AS row_count
    FROM candidates AS candidate
    LEFT JOIN scope_generations AS generation
      ON generation.generation_id = candidate.generation_id
    LEFT JOIN fact_records AS row
      ON row.scope_id = generation.scope_id
 AND row.generation_id = candidate.generation_id
    GROUP BY candidate.generation_id
),
support_counts AS (
    SELECT support.generation_id, COUNT(*) AS row_count
    FROM supply_chain_impact_finding_supports AS support
    WHERE support.generation_id = ANY($1::text[])
    GROUP BY support.generation_id
)
SELECT fact_counts.generation_id,
       fact_counts.row_count + COALESCE(support_counts.row_count, 0) AS own_facts
FROM fact_counts
LEFT JOIN support_counts
  ON support_counts.generation_id = fact_counts.generation_id
`

// SupportsPredrainDelete deletes up to $2 rows from
// supply_chain_impact_finding_supports for generation $1 in one bounded
// committed predrain batch (#11936). The inner SELECT seeks
// supply_chain_impact_finding_supports_generation_idx (guarded by
// generationRetentionKeyIndexesQuery) and the outer DELETE uses a Tid Scan on
// ctid, avoiding both a Seq Scan and per-row PK index probes.
//
// $1 generation id, $2 row limit.
const SupportsPredrainDelete = `-- retention: over-limit chunk supports delete
DELETE FROM supply_chain_impact_finding_supports
WHERE ctid = ANY(ARRAY(
    SELECT ctid
    FROM supply_chain_impact_finding_supports
    WHERE generation_id = $1
    LIMIT $2
))
`

// DeleteTerraformProviderDeclarationsForGenerations explicitly deletes
// terraform_provider_declarations rows for pruned generations using
// terraform_provider_declarations_generation_idx (#12225). The table omits a
// scope_generations FK to avoid cascade lock amplification during retention
// while keeping ingestion_scopes CASCADE for repository retirement.
//
// $1 array of generation ids.
const DeleteTerraformProviderDeclarationsForGenerations = `
DELETE FROM terraform_provider_declarations
WHERE generation_id = ANY($1::text[])
`

// DeleteTerraformModuleDeclarationsForGenerations explicitly deletes
// terraform_module_declarations rows for pruned generations using
// terraform_module_declarations_generation_idx (#12225). The table omits a
// scope_generations FK to avoid cascade lock amplification during retention
// while keeping ingestion_scopes CASCADE for repository retirement.
//
// $1 array of generation ids.
const DeleteTerraformModuleDeclarationsForGenerations = `
DELETE FROM terraform_module_declarations
WHERE generation_id = ANY($1::text[])
`
