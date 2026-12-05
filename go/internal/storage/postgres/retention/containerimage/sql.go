// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

import "time"

// Container-image support table names: the closed `table` label set of the
// rows-swept counter.
const (
	SupportsTable    = "container_image_identity_supports"
	SupportSetsTable = "container_image_identity_support_sets"
)

// Skip reasons: the closed `reason` label set of the skipped-sets counter.
const (
	// SkipLockBusy is a support set another session holds (advisory try lock,
	// support-set row lock, or child support row lock), skipped without waiting.
	SkipLockBusy = "lock_busy"
	// SkipLockTimeout is a batch that hit the 500ms relation-level lock timeout
	// (55P03) and rolled back.
	SkipLockTimeout = "lock_timeout"
	// SkipIneligible is a support set that is referenced by active_set_id or
	// last_set_id, younger than the grace window, or already deleted.
	SkipIneligible = "ineligible"
)

// Cap reasons: the closed `cap` label set of the capped-passes counter.
const (
	CapRows     = "rows"
	CapDeadline = "deadline"
	CapList     = "list"
)

// LockClass is the first key of the two-integer advisory lock that keeps
// concurrent sweepers off the same support set:
// pg_try_advisory_xact_lock(12152, hashtext(set_id_hex)).
const LockClass = 12152

// BatchSets is the maximum number of support sets claimed in one batch
// transaction. Child rows are bounded separately by BatchRows.
const BatchSets = 50

// BatchRows is the hard ceiling on child container_image_identity_supports rows
// deleted in a single transaction (<= 10,000 rows/tx).
const BatchRows = 10_000

// CensusListLimit is the maximum number of unreferenced support sets listed by
// one census pass; counts saturate here.
const CensusListLimit = 5000

// DefaultRowCap bounds total deleted rows per sweep pass when unset.
const DefaultRowCap int64 = 100_000

// DefaultGraceWindow protects recently created unreferenced support sets from
// concurrent publication or snapshot races.
const DefaultGraceWindow = time.Hour

// lockTimeoutSetting bounds relation-level lock waits (DDL / VACUUM FULL).
// Row locks always use FOR UPDATE ... SKIP LOCKED and never wait.
const lockTimeoutSetting = "500ms"

// censusStatementTimeoutSetting bounds the read-only census transaction.
const censusStatementTimeoutSetting = "60s"

const (
	setLockTimeoutQuery      = `SELECT set_config('lock_timeout', $1, true)`
	setStatementTimeoutQuery = `SELECT set_config('statement_timeout', $1, true)`
)

// censusSetsQuery lists unreferenced support sets older than the grace window,
// ordered oldest-first and bounded by $2 (CensusListLimit + 1 for saturation).
// Separate NOT EXISTS clauses on active_set_id and last_set_id let PostgreSQL
// probe both partial indexes (active_set_idx and migration 425's last_set_idx)
// without falling back to a sequential scan.
const censusSetsQuery = `-- container image support retention: census unreferenced support sets
SELECT encode(s.set_id, 'hex')
FROM container_image_identity_support_sets s
WHERE s.created_at < now() - ($1::bigint * interval '1 microsecond')
  AND NOT EXISTS (
      SELECT 1
      FROM container_image_identity_scope_state st
      WHERE st.active_set_id = s.set_id
  )
  AND NOT EXISTS (
      SELECT 1
      FROM container_image_identity_scope_state st
      WHERE st.last_set_id = s.set_id
  )
ORDER BY s.created_at ASC, s.set_id ASC
LIMIT $2
`

// tryLockQuery takes transaction-scoped per-set advisory try-locks under
// LockClass 12152. The literal 12152 is scanned by the module-wide advisory
// lock uniqueness test.
const tryLockQuery = `-- container image support retention: try-lock support sets
SELECT c.set_id_hex,
       pg_try_advisory_xact_lock(12152, hashtext(c.set_id_hex)) AS locked
FROM unnest($1::text[]) AS c(set_id_hex)
`

// classifyQuery re-checks eligibility (grace window and neither active_set_id
// nor last_set_id reference) and locks eligible support-set rows FOR UPDATE
// SKIP LOCKED inside a materialized CTE so the batch never waits on a row lock.
const classifyQuery = `-- container image support retention: classify and lock support sets
WITH wanted AS (
    SELECT w.set_id_hex, decode(w.set_id_hex, 'hex') AS set_id
    FROM unnest($1::text[]) AS w(set_id_hex)
),
candidate AS (
    SELECT w.set_id_hex, w.set_id
    FROM wanted w
    JOIN container_image_identity_support_sets s ON s.set_id = w.set_id
    WHERE s.created_at < now() - ($2::bigint * interval '1 microsecond')
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.active_set_id = s.set_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.last_set_id = s.set_id
      )
),
locked AS MATERIALIZED (
    SELECT s.set_id
    FROM container_image_identity_support_sets s
    JOIN candidate c ON c.set_id = s.set_id
    WHERE s.created_at < now() - ($2::bigint * interval '1 microsecond')
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.active_set_id = s.set_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.last_set_id = s.set_id
      )
    ORDER BY s.set_id
    FOR UPDATE OF s SKIP LOCKED
)
SELECT w.set_id_hex,
       c.set_id IS NOT NULL AS predicates_hold,
       l.set_id IS NOT NULL AS claimed
FROM wanted w
LEFT JOIN candidate c ON c.set_id = w.set_id
LEFT JOIN locked l ON l.set_id = w.set_id
`

// deleteSupportsQuery deletes up to $3 (<= 10,000) child support rows per
// transaction from claimed sets inside a materialized FOR UPDATE SKIP LOCKED
// CTE, re-asserting the grace window and both active_set_id / last_set_id
// anti-joins at write time.
const deleteSupportsQuery = `-- container image support retention: delete supports
WITH wanted AS (
    SELECT decode(id, 'hex') AS set_id
    FROM unnest($1::text[]) AS id
),
picked AS MATERIALIZED (
    SELECT sup.set_id, sup.digest, sup.support_id
    FROM container_image_identity_supports sup
    JOIN wanted w ON w.set_id = sup.set_id
    JOIN container_image_identity_support_sets s ON s.set_id = sup.set_id
    WHERE s.created_at < now() - ($2::bigint * interval '1 microsecond')
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.active_set_id = s.set_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.last_set_id = s.set_id
      )
    ORDER BY sup.set_id, sup.digest, sup.support_id
    LIMIT $3
    FOR UPDATE OF sup SKIP LOCKED
)
DELETE FROM container_image_identity_supports sup
USING picked p
WHERE sup.set_id = p.set_id
  AND sup.digest = p.digest
  AND sup.support_id = p.support_id
`

// deleteSetsQuery deletes empty parent support-set rows inside a materialized
// FOR UPDATE SKIP LOCKED CTE, re-asserting grace, active_set_id / last_set_id
// non-membership, and that no child support rows remain.
const deleteSetsQuery = `-- container image support retention: delete support sets
WITH wanted AS (
    SELECT decode(id, 'hex') AS set_id
    FROM unnest($1::text[]) AS id
),
picked AS MATERIALIZED (
    SELECT s.set_id
    FROM container_image_identity_support_sets s
    JOIN wanted w ON w.set_id = s.set_id
    WHERE s.created_at < now() - ($2::bigint * interval '1 microsecond')
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.active_set_id = s.set_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_scope_state st
          WHERE st.last_set_id = s.set_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM container_image_identity_supports sup
          WHERE sup.set_id = s.set_id
      )
    FOR UPDATE OF s SKIP LOCKED
)
DELETE FROM container_image_identity_support_sets s
USING picked p
WHERE s.set_id = p.set_id
`

// settleQuery reports which claimed support sets still have any parent or child
// row after the batch's deletes.
const settleQuery = `-- container image support retention: settle claimed support sets
SELECT c.set_id_hex
FROM unnest($1::text[]) AS c(set_id_hex)
WHERE EXISTS (
    SELECT 1
    FROM container_image_identity_supports sup
    WHERE sup.set_id = decode(c.set_id_hex, 'hex')
)
   OR EXISTS (
    SELECT 1
    FROM container_image_identity_support_sets s
    WHERE s.set_id = decode(c.set_id_hex, 'hex')
)
`
