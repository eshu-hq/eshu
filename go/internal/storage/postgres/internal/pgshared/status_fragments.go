// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"crypto/sha256"
	"encoding/hex"
)

// ActiveFactWorkItemsScopeJoinWhere is the shared generation join and filter
// for fact_work_items reads. It needs the active_fact_work_items_scope_state
// CTE earlier in the same WITH list and requires the work item's generation
// to belong to its scope. It hides unleased reducer and projector rows on a
// generation older than the scope's active one (older ingested_at, or equal
// ingested_at with a smaller generation_id) or on a retired scope whose
// active_generation_id is NULL and generation status is superseded (#13681).
// Claimed/running rows stay visible so a live stale worker remains diagnosable
// instead of disappearing, and active-generation failures or dead letters stay
// visible so real degradation still surfaces. The root package and the status
// store leaf share it verbatim so observer and status reads cannot drift.
const ActiveFactWorkItemsScopeJoinWhere = `
  JOIN active_fact_work_items_scope_state AS scope_state
    ON scope_state.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  WHERE NOT (
    work.stage IN ('reducer', 'projector')
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        scope_state.present_active_generation_id IS NOT NULL
        AND work.generation_id <> scope_state.active_generation_id
        AND (
          stale_generation.ingested_at < scope_state.active_ingested_at
          OR (
            stale_generation.ingested_at = scope_state.active_ingested_at
            AND stale_generation.generation_id < scope_state.present_active_generation_id
          )
        )
      )
      OR (
        scope_state.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )`

// AbandonedHistoricalFailedWorkItemsPredicateSQL identifies unleased terminal
// failed/dead-letter reducer or projector rows on never-activated failed
// generations older than the 7-day failed-generation retention window whose
// owning scope has no active generation, has no live work in progress, and is
// either a one-shot vulnerability_intelligence scope or a repository scope no
// longer selected upstream (#13681). The repository arm intentionally keys on
// live repository_selection_observations: DeleteExpiredObservations preserves
// not_listed rows while their selector marker remains active (#7840), and if a
// selector is abandoned and its observations are swept the predicate fails
// closed by counting the unobserved repository again rather than silently
// suppressing it (unfiltered dead-letter rows also remain visible via admin
// operations drilldown). Callers bind $1 as asOf (timestamptz) and negate it
// inside AND NOT (...) alongside ActiveFactWorkItemsScopeJoinWhere.
const AbandonedHistoricalFailedWorkItemsPredicateSQL = `work.stage IN ('reducer', 'projector')
    AND work.status IN ('failed', 'dead_letter')
    AND scope_state.active_generation_id IS NULL
    AND stale_generation.status = 'failed'
    AND stale_generation.activated_at IS NULL
    AND stale_generation.ingested_at < $1::timestamptz - INTERVAL '7 days'
    AND (
      scope_state.scope_kind = 'vulnerability_intelligence'
      OR (
        scope_state.scope_kind = 'repository'
        AND EXISTS (
          SELECT 1
          FROM repository_selection_observations AS sel
          WHERE sel.scope_id = work.scope_id
            AND sel.state <> 'selected'
        )
        AND NOT EXISTS (
          SELECT 1
          FROM repository_selection_observations AS sel
          WHERE sel.scope_id = work.scope_id
            AND sel.state = 'selected'
        )
      )
    )
    AND NOT EXISTS (
      SELECT 1
      FROM fact_work_items AS live
      WHERE live.generation_id = work.generation_id
        AND live.status IN ('pending', 'claimed', 'running', 'retrying')
    )`

// ActiveCollectorScopesCTE selects the active generation of every readiness
// collector family. It is shared by the collector evidence summary writer in
// the root package and the status store leaf's readiness read so the
// active-scope set cannot drift between writer and reader. It is cheap: it
// scans ingestion_scopes / scope_generations (one row per scope), never
// fact_records. activated_at feeds only the incremental refresh's dirty-scope
// signal (#12925); the read and the full resweep ignore it.
const ActiveCollectorScopesCTE = `active_scopes AS (
SELECT
    scope.collector_kind,
    scope.scope_id,
    scope.active_generation_id AS generation_id,
    scope.source_system,
    COALESCE(NULLIF(BTRIM(scope.payload ->> 'instance_id'), ''), '') AS scope_instance_id,
    generation.observed_at,
    generation.ingested_at,
    generation.activated_at,
    COALESCE((generation.payload ->> 'stream_dropped')::boolean, false) AS stream_dropped
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
WHERE scope.active_generation_id IS NOT NULL
  AND scope.collector_kind IN (
    'aws',
    'ci_cd_run',
    'cloudflare',
    'documentation',
    'git',
    'grafana',
    'jira',
    'kubernetes_live',
    'loki',
    'oci_registry',
    'package_registry',
    'pagerduty',
    'prometheus_mimir',
    'sbom_attestation',
    'scanner_worker',
    'security_alert',
    'tempo',
    'terraform_state',
    'vault_live',
    'vulnerability_intelligence'
)
  AND generation.status = 'active'
)`

// RetentionHashID returns the hex SHA-256 of kind and value joined by a NUL
// separator. Generation retention stamps these hashed identifiers into its
// retention events, and the status store leaf's changed-since read recomputes
// them to match a scope/generation against the recorded events, so both sides
// share this one definition.
func RetentionHashID(kind string, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

// ActiveFactWorkItemsScopeStateCTE resolves each scope's active generation once
// (#6794): one row per scope, with the active generation's id and ingested_at
// when that generation exists and belongs to the scope. It is hash-joined to
// the work rows instead of joining ingestion_scopes and the active
// scope_generations row once per work item, which made Postgres underestimate
// the (scope_id, generation_id) join by orders of magnitude and pick two index
// probes per work item. AS MATERIALIZED is load-bearing: the CTE is referenced
// once, and the inlined form planned back into the same per-row nested loops.
// The LATERAL ... LIMIT 1 lookup is one primary-key probe per scope; without
// LIMIT 1 the planner flattened it into a full scan of scope_generations.
const ActiveFactWorkItemsScopeStateCTE = `active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.scope_kind,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM ingestion_scopes AS scope
  LEFT JOIN LATERAL (
    SELECT generation.generation_id, generation.ingested_at
    FROM scope_generations AS generation
    WHERE generation.generation_id = scope.active_generation_id
      AND generation.scope_id = scope.scope_id
    -- generation_id is the primary key; LIMIT 1 keeps this a per-scope
    -- index probe instead of letting the planner flatten it into a scan.
    LIMIT 1
  ) AS active_generation ON TRUE
)`

// ActiveFactWorkItemsFromWhere preserves the original work input for every
// observer except the status summary.
const ActiveFactWorkItemsFromWhere = "FROM fact_work_items AS work" + ActiveFactWorkItemsScopeJoinWhere

// ActiveFactWorkItemsCTE keeps live status, drain, and observer reads from
// reporting unleased reducer and projector rows whose generation is older than
// the scope's current active generation (see ActiveFactWorkItemsFromWhere).
//
// The constant expands to two CTEs, so embed it as `WITH ` + ActiveFactWorkItemsCTE
// followed by any further CTEs; the name active_fact_work_items_scope_state is
// reserved by it. The status snapshot does not embed it per read: it evaluates
// active_fact_work_items once for all five consumers (activeWorkSummaryQuery).
const ActiveFactWorkItemsCTE = `
` + ActiveFactWorkItemsScopeStateCTE + `,
active_fact_work_items AS (
  SELECT work.*
  ` + ActiveFactWorkItemsFromWhere + `
)
`

// ActiveFactWorkItemsPerRowCTE is the per-row form of ActiveFactWorkItemsCTE
// with the same row semantics: it joins ingestion_scopes and the active
// scope_generations row once per work item instead of materializing per-scope
// state first. Selective probes use it: the drain EXISTS
// (activeReducerGraphWorkQuery) stops at the first visible match, and the
// write-backpressure count (reducerGraphWriteTimeoutDepthQuery) touches only
// its few matching rows, while the materialized form must build one row per
// ingestion scope first (#6794 review F-03, on a 5k-scope fixture: drain EXISTS
// 0.1ms to 5ms with one qualifying row, backpressure count 0.6ms to 4.8ms with
// 50). Full-set aggregates keep the materialized form.
// TestActiveFactWorkItemsFormsSelectTheSameRows keeps the two forms in step.
const ActiveFactWorkItemsPerRowCTE = `
active_fact_work_items AS (
  SELECT work.*
  FROM fact_work_items AS work
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  LEFT JOIN scope_generations AS active_generation
    ON scope.active_generation_id = active_generation.generation_id
   AND active_generation.scope_id = work.scope_id
  WHERE NOT (
    work.stage IN ('reducer', 'projector')
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        active_generation.generation_id IS NOT NULL
        AND work.generation_id <> scope.active_generation_id
        AND (
          stale_generation.ingested_at < active_generation.ingested_at
          OR (
            stale_generation.ingested_at = active_generation.ingested_at
            AND stale_generation.generation_id < active_generation.generation_id
          )
        )
      )
      OR (
        scope.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
)
`

// supersedeInactiveReducerGenerationsJoin is the LATERAL join chain the sweep
// composes onto fact_work_items AS stale (#11703): joining ingestion_scopes
// first and probing scope_generations via LATERAL LIMIT 1 avoids the composite
// (scope_id, generation_id) 1-row misestimate that would otherwise turn a
// LEFT JOIN on active_generation into a Cartesian nested loop over all scopes.
