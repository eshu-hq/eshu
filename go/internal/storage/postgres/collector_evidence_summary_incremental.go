// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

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
