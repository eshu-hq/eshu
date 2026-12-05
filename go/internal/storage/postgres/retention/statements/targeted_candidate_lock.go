// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package statements

// TargetedCandidateLock re-locks the provisionally selected set after the
// selection's savepoint rollback (#7334 fix 1): the candidate query's
// per-class predicates (#11936) for the given (scope, generation) pairs, in
// deterministic (scope_id, generation_id) order so two overlapping passes
// lock rows in the same sequence, FOR UPDATE OF generation, scope SKIP
// LOCKED, so the delete holds only the rows it is about to prune.
//
// The re-lock re-checks uncovered-writer coverage (#7903) directly on the
// locked scope_generations relation so Read Committed EvalPlanQual catches a
// concurrent write-start marker commit (#12049), delta-base protection (#7802),
// same-SHA exemption (#7981), synthetic scope exclusion (#10566), per-class
// eligibility (deactivated, vuln_intel, failed, general, #11936), and live work
// (including pending rows for the failed class only, #12049) under one
// snapshot so a candidate that flipped state after selection is dropped or
// reported as skipped instead of deleted. Callers must immediately follow with
// LockAndRecheckCandidateWork so work status and the write-start marker are
// also verified after fact_work_items rows are locked.
//
// Output columns match CandidateQuery: scope_id, generation_id, scope_kind,
// superseded_at (ingested_at for failed), observed_at, uncovered,
// source_commit_sha, is_delta, freshness_hint, delta_protected,
// retention_class.
//
// Parameters:
//
//   - $1 soft cutoff (now - MaxSupersededAge)
//   - $2 general active min superseded generations
//   - $3 excluded generation ids
//   - $4 scope ids
//   - $5 generation ids
//   - $6 hard-ceiling cutoff (now - HardMaxSupersededAge)
//   - $7 vulnerability_intelligence active min superseded generations
//   - $8 deactivated scope grace cutoff (now - DeactivatedMaxSupersededAge)
//   - $9 failed generation grace cutoff (now - FailedMaxAge)
const TargetedCandidateLock = `-- retention: targeted candidate lock
WITH last_activated_full_write AS MATERIALIZED (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        generation.projection_write_started_at AS full_write_started_at
    FROM scope_generations AS generation
    WHERE generation.scope_id = ANY($4::text[])
      AND generation.is_delta = false
      AND generation.activated_at IS NOT NULL
    ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
),
delta_base AS (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        generation.generation_id AS base_generation_id,
        generation.ingested_at AS base_ingested_at
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope ON scope.scope_id = generation.scope_id
    JOIN scope_generations AS active ON active.generation_id = scope.active_generation_id
    WHERE generation.scope_id = ANY($4::text[])
      AND scope.scope_id = ANY($4::text[])
      AND active.scope_id = ANY($4::text[])
      AND active.is_delta = true
      AND generation.is_delta = false
      AND generation.activated_at IS NOT NULL
    ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
),
provisional AS (
    SELECT generation.scope_id, generation.generation_id, scope.scope_kind,
        CASE
            WHEN generation.status = 'superseded' AND generation.superseded_at IS NOT NULL THEN generation.superseded_at
            ELSE generation.ingested_at
        END AS superseded_at,
        generation.observed_at,
        COALESCE(generation.source_commit_sha, '') AS source_commit_sha,
        generation.is_delta,
        COALESCE(generation.freshness_hint, '') AS freshness_hint,
        CASE
            WHEN generation.activated_at IS NULL
                 AND (generation.status = 'failed'
                      OR (generation.status = 'superseded' AND generation.superseded_at IS NULL)) THEN 'failed'
            WHEN scope.active_generation_id IS NULL THEN 'deactivated'
            WHEN scope.scope_kind = 'vulnerability_intelligence' THEN 'vuln_intel'
            ELSE 'general'
        END AS retention_class,
        COALESCE(last_full.full_write_started_at, '-infinity'::timestamptz) AS full_write_started_at,
        (generation.projection_write_started_at IS NOT NULL
         AND generation.activated_at IS NULL
         AND generation.projection_write_started_at > COALESCE(last_full.full_write_started_at, '-infinity'::timestamptz)) AS uncovered,
        (base.base_generation_id IS NOT NULL
         AND (generation.generation_id = base.base_generation_id
              OR (generation.ingested_at, generation.generation_id) > (base.base_ingested_at, base.base_generation_id))) AS delta_protected
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope ON scope.scope_id = generation.scope_id
    LEFT JOIN last_activated_full_write AS last_full ON last_full.scope_id = generation.scope_id
    LEFT JOIN delta_base AS base ON base.scope_id = generation.scope_id
    WHERE generation.scope_id = ANY($4::text[])
      AND generation.generation_id = ANY($5::text[])
      AND generation.generation_id <> ALL($3::text[])
      AND scope.scope_kind <> 'synthetic'
),
locked_members AS (
    SELECT provisional.scope_id, provisional.generation_id, provisional.scope_kind,
        provisional.superseded_at, provisional.observed_at,
        provisional.source_commit_sha, provisional.is_delta, provisional.freshness_hint,
        provisional.retention_class
    FROM provisional
    JOIN scope_generations AS generation ON generation.generation_id = provisional.generation_id
    JOIN ingestion_scopes AS scope ON scope.scope_id = provisional.scope_id
    WHERE NOT provisional.uncovered
      AND NOT provisional.delta_protected
      AND NOT (
          generation.projection_write_started_at IS NOT NULL
          AND generation.activated_at IS NULL
          AND generation.projection_write_started_at > provisional.full_write_started_at
      )
      AND generation.generation_id IS DISTINCT FROM scope.active_generation_id
      AND scope.scope_kind <> 'synthetic'
      AND (
          ((generation.status = 'failed'
            OR (generation.status = 'superseded' AND generation.superseded_at IS NULL))
           AND generation.activated_at IS NULL
           AND generation.ingested_at < $9)
          OR (generation.status = 'superseded'
              AND generation.superseded_at IS NOT NULL
              AND (
                  (scope.active_generation_id IS NULL
                   AND (generation.superseded_at < $8 OR generation.superseded_at < $6))
                  OR (scope.active_generation_id IS NOT NULL
                      AND ((generation.superseded_at < $1 AND (
                          (SELECT count(*)
                           FROM scope_generations AS newer
                           WHERE newer.scope_id = generation.scope_id
                             AND newer.status = 'superseded'
                             AND newer.generation_id <> ALL($3::text[])
                             AND newer.superseded_at IS NOT NULL
                             AND (newer.superseded_at, newer.generation_id) > (generation.superseded_at, generation.generation_id)
                          ) >= CASE WHEN scope.scope_kind = 'vulnerability_intelligence' THEN $7::bigint ELSE $2::bigint END
                          OR (
                              COALESCE(generation.source_commit_sha, '') <> ''
                              AND EXISTS (
                                  SELECT 1 FROM scope_generations AS newer
                                  WHERE newer.scope_id = generation.scope_id
                                    AND newer.generation_id <> generation.generation_id
                                    AND newer.source_commit_sha = generation.source_commit_sha
                                    AND newer.is_delta = generation.is_delta
                                    AND COALESCE(newer.freshness_hint, '') = COALESCE(generation.freshness_hint, '')
                                    AND (newer.generation_id = scope.active_generation_id
                                         OR (newer.status = 'superseded' AND newer.superseded_at IS NOT NULL
                                             AND (newer.superseded_at, newer.generation_id) > (generation.superseded_at, generation.generation_id)))
                              )
                          ))) OR generation.superseded_at < $6))
              ))
      )
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS work
          WHERE work.generation_id = generation.generation_id
            AND (
                work.status IN ('claimed', 'running', 'retrying')
                OR (generation.status = 'failed' AND work.status = 'pending')
            )
      )
    ORDER BY generation.scope_id, generation.generation_id
    FOR UPDATE OF generation, scope SKIP LOCKED
)
SELECT locked.scope_id, locked.generation_id, locked.scope_kind, locked.superseded_at, locked.observed_at, false AS uncovered,
    locked.source_commit_sha, locked.is_delta, locked.freshness_hint, false AS delta_protected, locked.retention_class
FROM locked_members AS locked
UNION ALL
SELECT provisional.scope_id, provisional.generation_id, provisional.scope_kind, provisional.superseded_at, provisional.observed_at, true AS uncovered,
    provisional.source_commit_sha, provisional.is_delta, provisional.freshness_hint, false AS delta_protected, provisional.retention_class
FROM provisional
WHERE provisional.uncovered
UNION ALL
SELECT provisional.scope_id, provisional.generation_id, provisional.scope_kind, provisional.superseded_at, provisional.observed_at, false AS uncovered,
    provisional.source_commit_sha, provisional.is_delta, provisional.freshness_hint, true AS delta_protected, provisional.retention_class
FROM provisional
WHERE provisional.delta_protected
  AND NOT provisional.uncovered
`

// LockAndRecheckCandidateWorkMarker tags LockAndRecheckCandidateWork so
// pg_stat_statements and unit test doubles distinguish it from
// TargetedCandidateLock and the final delete-order lock (#12049).
const LockAndRecheckCandidateWorkMarker = "-- retention: lock and recheck candidate work"

// LockAndRecheckCandidateWork locks every fact_work_items row of the already
// relocked candidate generations in work_item_id COLLATE "C" order (#8261)
// with FOR UPDATE NOWAIT and rechecks, in a fresh post-lock snapshot over the
// locked work rows, whether any candidate now carries protected work (claimed,
// running, retrying for any class, or pending for the unfenced failed class)
// or an uncovered write-start marker (#12049). NOWAIT prevents a lock-order
// inversion deadlock (SQLSTATE 40P01) against opposite-order writers
// (RefuseDeltaBaseline, refinalizeScopeProjectionsQuery, Heartbeat supersede)
// that lock fact_work_items before scope_generations; callers catch SQLSTATE
// 55P03 via a SAVEPOINT and safely drop any contended candidate.
//
// Parameters:
//
//   - $1 generation ids (the covered generations locked by TargetedCandidateLock)
//   - $2 scope ids (their owning scopes, for the fresh last_activated_full_write horizon)
const LockAndRecheckCandidateWork = LockAndRecheckCandidateWorkMarker + `
WITH locked_work AS MATERIALIZED (
    SELECT work.generation_id, work.status
    FROM fact_work_items AS work
    WHERE work.generation_id = ANY($1::text[])
    ORDER BY work.work_item_id COLLATE "C"
    FOR UPDATE NOWAIT
),
work_flags AS (
    SELECT
        work.generation_id,
        bool_or(work.status IN ('claimed', 'running', 'retrying')) AS has_active_work,
        bool_or(work.status = 'pending') AS has_pending_work
    FROM locked_work AS work
    GROUP BY work.generation_id
),
last_activated_full_write AS MATERIALIZED (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        generation.projection_write_started_at AS full_write_started_at
    FROM scope_generations AS generation
    WHERE generation.scope_id = ANY($2::text[])
      AND generation.is_delta = false
      AND generation.activated_at IS NOT NULL
    ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
),
rechecked AS (
    SELECT
        generation.generation_id,
        (COALESCE(flags.has_active_work, false)
         OR (generation.status = 'failed' AND COALESCE(flags.has_pending_work, false))) AS has_protected_work,
        (generation.projection_write_started_at IS NOT NULL
         AND generation.activated_at IS NULL
         AND generation.projection_write_started_at > COALESCE(last_full.full_write_started_at, '-infinity'::timestamptz)) AS uncovered
    FROM scope_generations AS generation
    LEFT JOIN work_flags AS flags
      ON flags.generation_id = generation.generation_id
    LEFT JOIN last_activated_full_write AS last_full
      ON last_full.scope_id = generation.scope_id
    WHERE generation.generation_id = ANY($1::text[])
)
SELECT rechecked.generation_id, rechecked.has_protected_work, rechecked.uncovered
FROM rechecked
WHERE rechecked.has_protected_work OR rechecked.uncovered
`

// FenceFailedGenerationForPredrainMarker tags FenceFailedGenerationForPredrain
// so pg_stat_statements and test doubles identify the atomic predrain fence.
const FenceFailedGenerationForPredrainMarker = "-- retention: fence failed generation before predrain delete"

// FenceFailedGenerationForPredrain durably fences an eligible never-activated
// failed generation out of every replay and refinalize path inside the same
// predrain batch transaction that commits its first irreversible fact_records
// or supports deletion (#12049). It sets scope_generations.status = 'superseded'
// while keeping superseded_at NULL (so the row stays in the failed retention
// class across subsequent chunks and final prune without entering the
// superseded rank window), and marks the generation's already-locked terminal
// (dead_letter, failed) fact_work_items rows superseded so a concurrent
// ReplayFailedWorkItems whose snapshot predated this commit drops the row
// under PostgreSQL Read Committed EvalPlanQual.
//
// Parameters:
//
//   - $1 scope id
//   - $2 generation id
//   - $3 fence timestamp (updated_at on fenced work rows)
const FenceFailedGenerationForPredrain = FenceFailedGenerationForPredrainMarker + `
WITH fenced_generation AS (
    UPDATE scope_generations
    SET status = 'superseded'
    WHERE scope_id = $1
      AND generation_id = $2
      AND status = 'failed'
      AND activated_at IS NULL
      AND superseded_at IS NULL
    RETURNING generation_id
)
UPDATE fact_work_items
SET status = 'superseded',
    lease_owner = NULL,
    claim_until = NULL,
    updated_at = $3
WHERE generation_id IN (SELECT generation_id FROM fenced_generation)
  AND status IN ('dead_letter', 'failed')
`
