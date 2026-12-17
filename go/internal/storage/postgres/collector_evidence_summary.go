// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// activeCollectorScopesCTE selects the active generation of every readiness
// collector family. It is shared by the readiness read (status_collector_evidence.go)
// and the resweep below so the active-scope set cannot drift between writer and
// reader. It is cheap: it scans ingestion_scopes / scope_generations (one row per
// scope), never fact_records. activated_at feeds only the incremental refresh's
// dirty-scope signal (#12925); the read and the full resweep ignore it.
const activeCollectorScopesCTE = `active_scopes AS (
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

// rebuildCollectorEvidenceSummarySQL reconciles collector_evidence_summary to the
// current active fact set in one atomic statement (#3466). The per-scope LATERAL
// aggregate is byte-equivalent to the pre-#3466 readiness aggregate, so
// observation_count, last_observed_at, and last_ingested_at stay exact; it just
// writes to the summary table instead of returning to the API.
//
// One statement = one snapshot, so a concurrent reader never sees a torn rebuild.
// The changed CTE pre-filters computed against existing collector_evidence_summary
// rows via LEFT JOIN + IS DISTINCT FROM so unchanged rows never reach INSERT ...
// ON CONFLICT at all: quiet resweeps generate zero row locks (no xmax dirtying or
// heap-lock WAL), zero dead tuples, and zero index churn on
// collector_evidence_summary. The upsert retains the same IS DISTINCT FROM guard
// as defense-in-depth under concurrent races. A sibling watermark_upserted CTE
// advances the 1-row collector_evidence_summary_materialization watermark
// monotonically (GREATEST) from the bound parameter ($1), never wall clock, so
// resume/replay is deterministic and LastCollectorEvidenceMaterializedAt stays
// O(1). A sibling full_watermark_upserted CTE advances the 1-row
// collector_evidence_summary_full_materialization watermark the same way; only
// this full resweep writes it, which is how the maintainer schedules the
// periodic full backstop between incremental refreshes (#12925). The final DELETE removes summary rows whose (scope_id, generation_id,
// evidence_source, source_system) is no longer in the recomputed active set.
// That delete-stale step is what makes the resweep self-healing for every change
// class — superseded generations, clean-to-fact transitions, and FK-cascade
// pruned generations all converge without per-key dirty tracking.
//
// Active scopes whose active generation holds zero live non-tombstone facts and
// is not marked stream_dropped (for example an empty OCI registry or a
// repository with zero open security alerts) emit a single 'clean_scan' row
// (observation_count = 0, generation timestamps) via NOT EXISTS against
// fact_computed so fact_records is scanned only once (#12477).
//
// source_system collapses the original NULL group (blank or whitespace-only
// source systems, previously NULLIF(BTRIM(...))) to the empty-string sentinel the
// primary key requires; the read reconstructs the no-source-system case by
// excluding empty-string source systems.
//
// collector_instance_id prefers the per-scope DISTINCT ON workflow_work_items
// identity (#10601: newest non-blank collector_instance_id by updated_at DESC,
// work_item_id ASC) and falls back to ingestion_scopes.payload->>'instance_id'
// stamped by extension-hosted collectors so pruned work-item history does not
// drop instance attribution (#12477).
const rebuildCollectorEvidenceSummarySQL = `
WITH ` + activeCollectorScopesCTE + `,
` + collectorEvidenceScopedInstancesHead + `active_scopes` + collectorEvidenceScopedInstancesTail +
	collectorEvidenceRecomputeCTEs + collectorEvidenceMaterializedWatermarkCTE + `,
` + collectorEvidenceFullWatermarkCTE + `
DELETE FROM collector_evidence_summary AS summary
WHERE NOT EXISTS (
    SELECT 1 FROM computed AS c
    WHERE c.scope_id = summary.scope_id
      AND c.generation_id = summary.generation_id
      AND c.evidence_source = summary.evidence_source
      AND c.source_system = summary.source_system
)
`

// collectorEvidenceScopedInstancesHead and collectorEvidenceScopedInstancesTail
// wrap the scope source of scoped_instances: active_scopes for the full
// resweep, dirty_scopes for the incremental refresh (#12925). Everything else
// in the per-scope recompute is shared text, so the two reconciles cannot
// compute different rows for the same scope.
const collectorEvidenceScopedInstancesHead = `scoped_instances AS (
SELECT
    scope.collector_kind,
    scope.scope_id,
    scope.generation_id,
    scope.source_system,
    scope.observed_at,
    scope.ingested_at,
    scope.stream_dropped,
    COALESCE(NULLIF(BTRIM(instance.collector_instance_id), ''), NULLIF(scope.scope_instance_id, ''), '') AS collector_instance_id
FROM `

const collectorEvidenceScopedInstancesTail = ` AS scope
LEFT JOIN LATERAL (
  SELECT workflow_item.collector_instance_id
  FROM workflow_work_items AS workflow_item
  WHERE workflow_item.collector_kind = scope.collector_kind
    AND workflow_item.scope_id = scope.scope_id
    AND workflow_item.generation_id = scope.generation_id
    AND NULLIF(BTRIM(workflow_item.collector_instance_id), '') IS NOT NULL
  ORDER BY workflow_item.updated_at DESC, workflow_item.work_item_id ASC
  LIMIT 1
) AS instance ON TRUE
),
`

// collectorEvidenceRecomputeCTEs is the per-scope recompute shared by both
// reconciles: fact_computed (the one fact_records aggregate), computed (plus
// the clean_scan fallback), changed (the write-on-change pre-filter), and the
// guarded upsert.
const collectorEvidenceRecomputeCTEs = `fact_computed AS (
SELECT
    scope.collector_kind,
    scope.scope_id,
    scope.generation_id,
    per_scope.evidence_source,
    per_scope.source_system,
    scope.collector_instance_id,
    per_scope.observation_count,
    per_scope.last_observed_at,
    per_scope.last_ingested_at
FROM scoped_instances AS scope
JOIN LATERAL (
  SELECT
    CASE
      WHEN fact.fact_kind LIKE ` + reducerDerivedFactKindLikePattern + ` THEN 'reducer_facts'
      ELSE 'source_facts'
    END AS evidence_source,
    COALESCE(NULLIF(BTRIM(fact.source_system), ''), '') AS source_system,
    COUNT(*) AS observation_count,
    MAX(fact.observed_at) AS last_observed_at,
    MAX(fact.ingested_at) AS last_ingested_at
  FROM fact_records AS fact
    WHERE fact.scope_id = scope.scope_id
      AND fact.generation_id = scope.generation_id
      AND fact.is_tombstone = FALSE
  GROUP BY evidence_source, source_system
) AS per_scope ON TRUE
),
computed AS (
    SELECT
        collector_kind,
        scope_id,
        generation_id,
        evidence_source,
        source_system,
        collector_instance_id,
        observation_count,
        last_observed_at,
        last_ingested_at
    FROM fact_computed
    UNION ALL
    SELECT
        scope.collector_kind,
        scope.scope_id,
        scope.generation_id,
        'clean_scan' AS evidence_source,
        COALESCE(NULLIF(BTRIM(scope.source_system), ''), '') AS source_system,
        scope.collector_instance_id,
        0::bigint AS observation_count,
        scope.observed_at AS last_observed_at,
        scope.ingested_at AS last_ingested_at
    FROM scoped_instances AS scope
    WHERE NOT scope.stream_dropped
      AND NOT EXISTS (
      SELECT 1 FROM fact_computed AS fc
      WHERE fc.scope_id = scope.scope_id
        AND fc.generation_id = scope.generation_id
    )
),
changed AS (
    SELECT
        c.scope_id,
        c.generation_id,
        c.collector_kind,
        c.evidence_source,
        c.source_system,
        c.collector_instance_id,
        c.observation_count,
        c.last_observed_at,
        c.last_ingested_at
    FROM computed AS c
    LEFT JOIN collector_evidence_summary AS existing
      ON existing.scope_id = c.scope_id
     AND existing.generation_id = c.generation_id
     AND existing.evidence_source = c.evidence_source
     AND existing.source_system = c.source_system
    WHERE existing.scope_id IS NULL
       OR existing.collector_kind IS DISTINCT FROM c.collector_kind
       OR existing.collector_instance_id IS DISTINCT FROM c.collector_instance_id
       OR existing.observation_count IS DISTINCT FROM c.observation_count
       OR existing.last_observed_at IS DISTINCT FROM c.last_observed_at
       OR existing.last_ingested_at IS DISTINCT FROM c.last_ingested_at
),
upserted AS (
    INSERT INTO collector_evidence_summary (
        scope_id, generation_id, collector_kind, evidence_source, source_system,
        collector_instance_id,
        observation_count, last_observed_at, last_ingested_at, materialized_at
    )
    SELECT
        scope_id, generation_id, collector_kind, evidence_source, source_system,
        collector_instance_id,
        observation_count, last_observed_at, last_ingested_at, $1
    FROM changed
    ON CONFLICT (scope_id, generation_id, evidence_source, source_system) DO UPDATE SET
        collector_kind = EXCLUDED.collector_kind,
        collector_instance_id = EXCLUDED.collector_instance_id,
        observation_count = EXCLUDED.observation_count,
        last_observed_at = EXCLUDED.last_observed_at,
        last_ingested_at = EXCLUDED.last_ingested_at,
        materialized_at = EXCLUDED.materialized_at
    WHERE collector_evidence_summary.collector_kind IS DISTINCT FROM EXCLUDED.collector_kind
       OR collector_evidence_summary.collector_instance_id IS DISTINCT FROM EXCLUDED.collector_instance_id
       OR collector_evidence_summary.observation_count IS DISTINCT FROM EXCLUDED.observation_count
       OR collector_evidence_summary.last_observed_at IS DISTINCT FROM EXCLUDED.last_observed_at
       OR collector_evidence_summary.last_ingested_at IS DISTINCT FROM EXCLUDED.last_ingested_at
),
`

// collectorEvidenceMaterializedWatermarkCTE advances the 1-row materialized_at
// watermark monotonically from $1. Both reconciles run it.
const collectorEvidenceMaterializedWatermarkCTE = `watermark_upserted AS (
    INSERT INTO collector_evidence_summary_materialization (singleton, materialized_at)
    VALUES (1, $1)
    ON CONFLICT (singleton) DO UPDATE SET
        materialized_at = GREATEST(collector_evidence_summary_materialization.materialized_at, EXCLUDED.materialized_at)
    WHERE collector_evidence_summary_materialization.materialized_at < EXCLUDED.materialized_at
)`

// collectorEvidenceFullWatermarkCTE advances the 1-row full_materialized_at
// watermark (migration 523) monotonically from $1. Only the full resweep runs
// it, so the maintainer can tell when the periodic full backstop is due.
const collectorEvidenceFullWatermarkCTE = `full_watermark_upserted AS (
    INSERT INTO collector_evidence_summary_full_materialization (singleton, full_materialized_at)
    VALUES (1, $1)
    ON CONFLICT (singleton) DO UPDATE SET
        full_materialized_at = GREATEST(collector_evidence_summary_full_materialization.full_materialized_at, EXCLUDED.full_materialized_at)
    WHERE collector_evidence_summary_full_materialization.full_materialized_at < EXCLUDED.full_materialized_at
)`

// CollectorEvidenceSummaryStore maintains collector_evidence_summary, the
// materialized read model for the collector-readiness surface (#3466). It needs
// both the resweep ExecContext and the watermark QueryContext, so it takes the
// shared ExecQueryer surface.
type CollectorEvidenceSummaryStore struct {
	DB db.ExecQueryer
}

// NewCollectorEvidenceSummaryStore wraps a DB handle for summary maintenance.
func NewCollectorEvidenceSummaryStore(database db.ExecQueryer) CollectorEvidenceSummaryStore {
	return CollectorEvidenceSummaryStore{DB: database}
}

// RebuildAllCollectorEvidence reconciles the entire collector_evidence_summary
// table to the current active fact set in one atomic statement. It is the #3466
// startup backfill and the safe full-resweep backstop; between full resweeps,
// RefreshChangedCollectorEvidence reconciles only dirty scopes. materializedAt
// is stamped as both the resweep and full-resweep watermarks.
func (s CollectorEvidenceSummaryStore) RebuildAllCollectorEvidence(ctx context.Context, materializedAt any) error {
	if s.DB == nil {
		return fmt.Errorf("collector evidence summary database is required")
	}
	if _, err := s.DB.ExecContext(ctx, rebuildCollectorEvidenceSummarySQL, materializedAt); err != nil {
		return fmt.Errorf("rebuild collector evidence summary: %w", err)
	}
	return nil
}

// lastCollectorEvidenceMaterializedAtSQL reads the newest resweep watermark.
// Once a post-519 resweep has written collector_evidence_summary_materialization,
// PostgreSQL short-circuits COALESCE on the 1-row primary-key lookup and never
// scans collector_evidence_summary; pre-first-resweep upgrades fall back to
// MAX(materialized_at) over collector_evidence_summary.
const lastCollectorEvidenceMaterializedAtSQL = `SELECT COALESCE(
    (SELECT materialized_at FROM collector_evidence_summary_materialization WHERE singleton = 1),
    (SELECT MAX(materialized_at) FROM collector_evidence_summary)
)`

// LastCollectorEvidenceMaterializedAt returns the newest resweep watermark from
// collector_evidence_summary_materialization (falling back to
// MAX(materialized_at) over collector_evidence_summary only before the first
// post-519 resweep). ok is false only when neither the singleton watermark nor
// any summary row exists (the table has never been materialized); after a
// post-519 resweep completes, ok is true even on an empty fleet.
func (s CollectorEvidenceSummaryStore) LastCollectorEvidenceMaterializedAt(ctx context.Context) (time.Time, bool, error) {
	if s.DB == nil {
		return time.Time{}, false, fmt.Errorf("collector evidence summary database is required")
	}
	rows, err := s.DB.QueryContext(ctx, lastCollectorEvidenceMaterializedAtSQL)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read collector evidence summary watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var watermark sql.NullTime
	if rows.Next() {
		if err := rows.Scan(&watermark); err != nil {
			return time.Time{}, false, fmt.Errorf("read collector evidence summary watermark: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("read collector evidence summary watermark: %w", err)
	}
	if !watermark.Valid {
		return time.Time{}, false, nil
	}
	return watermark.Time.UTC(), true, nil
}

// refreshChangedCollectorEvidenceSummarySQL is the #12925 incremental
// reconcile. It runs the full resweep's per-scope recompute
// (collectorEvidenceRecomputeCTEs, shared text) for dirty_scopes only, so the
// fact_records aggregate touches only scopes that may have changed instead of
// the whole active fleet.
//
// dirty_scopes is selected from active_scopes with zero fact_records reads. An
// active (scope_id, generation_id) is dirty when any of these holds:
//
//  1. it has no collector_evidence_summary row yet (a new scope or a newly
//     activated generation; collector_evidence_summary_pkey prefix probe);
//  2. its generation's observed_at, ingested_at, or activated_at is at or
//     after $2 (the same GREATEST expression scope_generations already
//     indexes);
//  3. a workflow_work_items row for the scope generation changed at or after
//     $2 (workflow_work_items_collector_scope_generation_updated_idx); this
//     also carries collector_instance_id changes;
//  4. a fact_work_items row for the scope generation changed at or after $2
//     (fact_work_items_scope_generation_idx), which covers source and
//     reducer fact writes driven by projector and reducer work.
//
// Two deletes keep the table exact. inactive_deleted prunes every summary row
// whose (scope_id, generation_id) is no longer an active scope generation
// (superseded, deactivated, or FK-cascade pruned), again with zero
// fact_records reads. The final delete removes, for dirty scopes only, rows
// whose key the recompute no longer produces (for example clean_scan once
// facts arrive). The two deletes touch disjoint rows: dirty_scopes is a subset
// of active_scopes. The delete-not-in-computed rule must never run over
// quiet scopes, because computed holds only dirty scopes.
//
// materialized_at advances monotonically from $1 like the full resweep; the
// full watermark is not touched, so the maintainer still runs the periodic
// full backstop. A change none of the four signals sees (a fact written with
// no work-item or generation timestamp movement, a generation payload change
// such as stream_dropped, or a writer transaction that commits more than the
// caller's lookback after it stamped updated_at) waits for that backstop.
const refreshChangedCollectorEvidenceSummarySQL = `
WITH ` + activeCollectorScopesCTE + `,
dirty_scopes AS MATERIALIZED (
SELECT scope.*
FROM active_scopes AS scope
WHERE NOT EXISTS (
    SELECT 1 FROM collector_evidence_summary AS existing_row
    WHERE existing_row.scope_id = scope.scope_id
      AND existing_row.generation_id = scope.generation_id
)
   OR GREATEST(scope.observed_at, scope.ingested_at, COALESCE(scope.activated_at, scope.observed_at)) >= $2
   OR EXISTS (
    SELECT 1 FROM workflow_work_items AS dirty_workflow_item
    WHERE dirty_workflow_item.collector_kind = scope.collector_kind
      AND dirty_workflow_item.scope_id = scope.scope_id
      AND dirty_workflow_item.generation_id = scope.generation_id
      AND dirty_workflow_item.updated_at >= $2
)
   OR EXISTS (
    SELECT 1 FROM fact_work_items AS dirty_work_item
    WHERE dirty_work_item.scope_id = scope.scope_id
      AND dirty_work_item.generation_id = scope.generation_id
      AND dirty_work_item.updated_at >= $2
)
),
` + collectorEvidenceScopedInstancesHead + `dirty_scopes` + collectorEvidenceScopedInstancesTail +
	collectorEvidenceRecomputeCTEs + collectorEvidenceMaterializedWatermarkCTE + `,
inactive_deleted AS (
    DELETE FROM collector_evidence_summary AS summary
    WHERE NOT EXISTS (
        SELECT 1 FROM active_scopes AS active
        WHERE active.scope_id = summary.scope_id
          AND active.generation_id = summary.generation_id
    )
)
DELETE FROM collector_evidence_summary AS summary
USING dirty_scopes AS dirty
WHERE summary.scope_id = dirty.scope_id
  AND summary.generation_id = dirty.generation_id
  AND NOT EXISTS (
    SELECT 1 FROM computed AS c
    WHERE c.scope_id = summary.scope_id
      AND c.generation_id = summary.generation_id
      AND c.evidence_source = summary.evidence_source
      AND c.source_system = summary.source_system
)
`

// RefreshChangedCollectorEvidence reconciles collector_evidence_summary for
// the active scopes that may have changed since since, and prunes rows of
// scope generations that are no longer active, in one atomic statement
// (#12925). materializedAt is stamped as the materialized_at watermark; the
// full watermark is left for RebuildAllCollectorEvidence. Callers pass a since
// bound below the previous materialization so in-flight writer transactions
// near that boundary are not missed.
func (s CollectorEvidenceSummaryStore) RefreshChangedCollectorEvidence(ctx context.Context, materializedAt any, since time.Time) error {
	if s.DB == nil {
		return fmt.Errorf("collector evidence summary database is required")
	}
	if _, err := s.DB.ExecContext(ctx, refreshChangedCollectorEvidenceSummarySQL, materializedAt, since); err != nil {
		return fmt.Errorf("refresh changed collector evidence summary: %w", err)
	}
	return nil
}

// lastFullCollectorEvidenceMaterializedAtSQL reads the 1-row full resweep
// watermark (migration 523).
const lastFullCollectorEvidenceMaterializedAtSQL = `SELECT full_materialized_at
FROM collector_evidence_summary_full_materialization WHERE singleton = 1`

// LastFullCollectorEvidenceMaterializedAt returns when the last full resweep
// committed. ok is false when no full resweep has committed since migration
// 523, so the maintainer runs one to populate it.
func (s CollectorEvidenceSummaryStore) LastFullCollectorEvidenceMaterializedAt(ctx context.Context) (time.Time, bool, error) {
	if s.DB == nil {
		return time.Time{}, false, fmt.Errorf("collector evidence summary database is required")
	}
	rows, err := s.DB.QueryContext(ctx, lastFullCollectorEvidenceMaterializedAtSQL)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read collector evidence summary full watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var watermark sql.NullTime
	if rows.Next() {
		if err := rows.Scan(&watermark); err != nil {
			return time.Time{}, false, fmt.Errorf("read collector evidence summary full watermark: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("read collector evidence summary full watermark: %w", err)
	}
	if !watermark.Valid {
		return time.Time{}, false, nil
	}
	return watermark.Time.UTC(), true, nil
}
