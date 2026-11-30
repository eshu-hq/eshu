// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

// RollupWriteAdvisoryLockKey is the transaction-scoped Postgres advisory lock
// key guarding writes to advisory_catalog_rollup and its child tables. It is
// layered underneath the cluster-wide IntentStore partition lease so even a
// lapsed lease cannot interleave concurrent batch commits.
//
// #nosec G101 -- PostgreSQL advisory lock key identifier, not a credential.
const RollupWriteAdvisoryLockKey = "eshu_advisory_catalog_rollup_write"

// RollupSweepFlightLockKey is the session-scoped Postgres advisory lock key
// held on a pinned connection for the entire duration of RunFullSweep (stream,
// batch writes, catchup dirty drain, and final completion stamp). External
// dirty drains take this lock shared (try-lock) so they never consume dirty
// marks while a sweep is in flight, and a second overlapping sweep refuses
// immediately even if the outer partition lease lapsed.
//
// #nosec G101 -- PostgreSQL advisory lock key identifier, not a credential.
const RollupSweepFlightLockKey = "eshu_advisory_catalog_rollup_sweep_flight"

// StateEnsureSQL creates the singleton advisory_catalog_rollup_state row if
// absent without overwriting an existing row (#7961 keeps migration 375
// DDL-only).
const StateEnsureSQL = `INSERT INTO advisory_catalog_rollup_state (
    singleton, contract_version, backfill_complete, sweep_cursor, sweep_id, updated_at
)
VALUES (1, $1, FALSE, '', 0, now())
ON CONFLICT (singleton) DO NOTHING`

// StateReadSQL reads the singleton rollup state row.
const StateReadSQL = `SELECT
    contract_version,
    backfill_complete,
    last_full_sweep_at,
    sweep_cursor,
    sweep_id,
    updated_at
FROM advisory_catalog_rollup_state
WHERE singleton = 1`

// StateReadyCheckSQL returns true when the rollup is ready for ContractVersion
// ($1): a singleton row with contract_version = $1 and backfill_complete = TRUE
// exists, and no row with contract_version > $1 exists.
const StateReadyCheckSQL = `SELECT EXISTS (
    SELECT 1
    FROM advisory_catalog_rollup_state
    WHERE singleton = 1
      AND contract_version = $1
      AND backfill_complete = TRUE
) AND NOT EXISTS (
    SELECT 1
    FROM advisory_catalog_rollup_state
    WHERE contract_version > $1
)`

// StateUpgradeContractSQL resets state when an older contract version is stored
// so the binary runs a fresh backfill under its current ContractVersion.
const StateUpgradeContractSQL = `UPDATE advisory_catalog_rollup_state
SET contract_version = $1,
    backfill_complete = FALSE,
    sweep_cursor = '',
    sweep_id = sweep_id + 1,
    updated_at = now()
WHERE singleton = 1
  AND contract_version < $1`

// StateStartSweepSQL atomically increments the monotonic sweep_id fence at the
// start of RunFullSweep and returns the new sweep_id and resume sweep_cursor.
const StateStartSweepSQL = `UPDATE advisory_catalog_rollup_state
SET sweep_id = sweep_id + 1,
    updated_at = now()
WHERE singleton = 1
  AND contract_version = $1
RETURNING sweep_id, sweep_cursor`

// StateAdvanceSweepCursorSQL persists the last committed key of an in-progress
// full sweep batch. Guarded by contract_version = $1 AND sweep_id = $2 so an
// older binary or superseded sweep can never regress cursor progress or mutate
// rollup rows.
const StateAdvanceSweepCursorSQL = `UPDATE advisory_catalog_rollup_state
SET sweep_cursor = $3,
    updated_at = now()
WHERE singleton = 1
  AND contract_version = $1
  AND sweep_id = $2`

// StateClearSweepCursorSQL clears sweep_cursor when the final full-sweep scan
// batch commits, leaving backfill_complete unchanged until the post-sweep
// catchup dirty drain completes.
const StateClearSweepCursorSQL = `UPDATE advisory_catalog_rollup_state
SET sweep_cursor = '',
    updated_at = now()
WHERE singleton = 1
  AND contract_version = $1
  AND sweep_id = $2`

// StateVerifySweepEpochSQL acquires the singleton state row lock and verifies
// (contract_version = $1 AND sweep_id = $2) inside catchup dirty-drain
// transactions invoked from RunFullSweep so a superseded sweep cannot commit
// recomputed rows or delete dirty marks after losing its sweep-flight lock.
const StateVerifySweepEpochSQL = `UPDATE advisory_catalog_rollup_state
SET updated_at = now()
WHERE singleton = 1
  AND contract_version = $1
  AND sweep_id = $2`

// StateBumpSweepEpochSQL increments sweep_id on external dirty-scope drains
// and direct key recomputes so any zombie RunFullSweep whose idle
// sweep-flight lock connection dropped inside the keep-alive window is
// immediately fenced out before DeleteStaleRollupRangeSQL,
// DeleteStaleRollupTailSQL, or completeSweepEpoch can delete or overwrite
// newly drained rows.
const StateBumpSweepEpochSQL = `UPDATE advisory_catalog_rollup_state
SET sweep_id = sweep_id + 1,
    updated_at = now()
WHERE singleton = 1`

// StateCompleteFullSweepSQL marks the full sweep complete and clears
// sweep_cursor once all sweep batches and the post-sweep catchup dirty drain
// have committed. Guarded by contract_version = $1 AND sweep_id = $2.
const StateCompleteFullSweepSQL = `UPDATE advisory_catalog_rollup_state
SET backfill_complete = TRUE,
    last_full_sweep_at = now(),
    sweep_cursor = '',
    updated_at = now()
WHERE singleton = 1
  AND contract_version = $1
  AND sweep_id = $2`

// DirtyQueueSnapshotSQL returns the high-water seq and row count of pending
// dirty scope marks.
const DirtyQueueSnapshotSQL = `SELECT COALESCE(MAX(seq), 0), COUNT(*)
FROM advisory_catalog_dirty_scopes`

// DirtyScopesListSQL returns up to $1 queued dirty scope rows ordered by seq
// ASC so the drain deletes only the exact seqs it actually observed and
// recomputed (preventing BIGSERIAL visibility races with concurrent commits).
const DirtyScopesListSQL = `SELECT
    seq,
    scope_id,
    COALESCE(generation_id, ''),
    COALESCE(prior_generation_id, '')
FROM advisory_catalog_dirty_scopes
ORDER BY seq ASC
LIMIT $1`

// DirtyScopesListUpToSQL returns up to $2 queued dirty scope rows with
// seq <= $1 ordered by seq ASC, bounding post-sweep catchup drains to marks
// captured before or during the sweep window.
const DirtyScopesListUpToSQL = `SELECT
    seq,
    scope_id,
    COALESCE(generation_id, ''),
    COALESCE(prior_generation_id, '')
FROM advisory_catalog_dirty_scopes
WHERE seq <= $1
ORDER BY seq ASC
LIMIT $2`

// DirtyScopesDeleteSeqsSQL deletes only the exact seqs observed and recomputed
// during a drain pass.
const DirtyScopesDeleteSeqsSQL = `DELETE FROM advisory_catalog_dirty_scopes
WHERE seq = ANY($1::bigint[])`

// DirtySeedFromFactsSQL collects distinct (advisory_key, advisory_norm) touched
// by the (scope_id, generation_id) pairs in $1/$2 via the per-kind active-scan
// partial indexes.
const DirtySeedFromFactsSQL = `WITH dirty_pairs(scope_id, generation_id) AS (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS t(scope_id, generation_id)
    WHERE scope_id <> '' AND generation_id <> ''
)
SELECT DISTINCT advisory_key, COALESCE(advisory_norm, '')
FROM (
    SELECT ` + AdvisoryKeyExprSQL + ` AS advisory_key,
           CASE
               WHEN LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
               THEN ` + GHSACopyNormExprSQL + `
               ELSE NULL
           END AS advisory_norm
    FROM fact_records AS fact
    JOIN dirty_pairs AS dp
      ON fact.scope_id = dp.scope_id
     AND fact.generation_id = dp.generation_id
    WHERE fact.fact_kind = 'vulnerability.cve'
      AND fact.is_tombstone = FALSE
    UNION ALL
    SELECT ` + AdvisoryKeyExprSQL + ` AS advisory_key,
           CASE
               WHEN LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
               THEN ` + GHSACopyNormExprSQL + `
               ELSE NULL
           END AS advisory_norm
    FROM fact_records AS fact
    JOIN dirty_pairs AS dp
      ON fact.scope_id = dp.scope_id
     AND fact.generation_id = dp.generation_id
    WHERE fact.fact_kind = 'vulnerability.affected_package'
      AND fact.is_tombstone = FALSE
    UNION ALL
    SELECT ` + AdvisoryKeyExprSQL + ` AS advisory_key,
           NULL::text AS advisory_norm
    FROM fact_records AS fact
    JOIN dirty_pairs AS dp
      ON fact.scope_id = dp.scope_id
     AND fact.generation_id = dp.generation_id
    WHERE fact.fact_kind = 'vulnerability.known_exploited'
      AND fact.is_tombstone = FALSE
) AS raw
WHERE advisory_key IS NOT NULL`

// DirtySeedFromScopeKeysSQL collects every advisory_key previously materialized
// for any dirty scope_id in $1, plus its stored ghsa_id/cve_id norms for
// one-hop GHSA expansion when the scope's facts are already gone or tombstoned.
const DirtySeedFromScopeKeysSQL = `SELECT DISTINCT
    sk.advisory_key,
    COALESCE(NULLIF(UPPER(TRIM(r.ghsa_id)), ''), ''),
    COALESCE(NULLIF(UPPER(TRIM(r.cve_id)), ''), '')
FROM advisory_catalog_rollup_scope_keys AS sk
LEFT JOIN advisory_catalog_rollup AS r
  ON r.advisory_key = sk.advisory_key
WHERE sk.scope_id = ANY($1)`

// ExpandNormsFromRollupSQL finds sibling advisory_keys already in the rollup
// whose advisory_key, UPPER(ghsa_id), or UPPER(cve_id) matches a touched norm
// in $1.
const ExpandNormsFromRollupSQL = `SELECT DISTINCT advisory_key
FROM advisory_catalog_rollup
WHERE advisory_key = ANY($1)
   OR (ghsa_id IS NOT NULL AND UPPER(ghsa_id) = ANY($1))
   OR (cve_id IS NOT NULL AND UPPER(cve_id) = ANY($1))`

// ExpandNormsFromActiveFactsSQL expands one hop across active GHSA
// vulnerability.cve and vulnerability.affected_package facts to find sibling
// advisory_keys sharing a touched advisory_norm in $1. The MATERIALIZED
// OFFSET 0 LATERAL probe forces per-norm index lookups on
// fact_records_vuln_ghsa_norm_active_idx before joining ingestion_scopes and
// scope_generations even when expression-index statistics are absent (#11857).
const ExpandNormsFromActiveFactsSQL = `WITH target_norms AS MATERIALIZED (
    SELECT DISTINCT advisory_norm
    FROM unnest($1::text[]) AS t(advisory_norm)
    WHERE advisory_norm IS NOT NULL AND advisory_norm <> ''
),
matched AS MATERIALIZED (
    SELECT
        fact.scope_id,
        fact.generation_id,
        fact.advisory_key
    FROM target_norms AS tn
    CROSS JOIN LATERAL (
        SELECT
            fact.scope_id,
            fact.generation_id,
            ` + AdvisoryKeyExprSQL + ` AS advisory_key
        FROM fact_records AS fact
        WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
          AND fact.is_tombstone = FALSE
          AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
          AND ` + GHSACopyNormExprSQL + ` = tn.advisory_norm
        OFFSET 0
    ) AS fact
)
SELECT DISTINCT matched.advisory_key
FROM matched
JOIN ingestion_scopes AS scope
  ON matched.scope_id = scope.scope_id
 AND scope.active_generation_id = matched.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = matched.scope_id
 AND generation.generation_id = matched.generation_id
WHERE generation.status = 'active'
  AND matched.advisory_key IS NOT NULL`
