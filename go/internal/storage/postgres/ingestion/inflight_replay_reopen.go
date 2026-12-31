// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// flagInFlightRelationshipReplayQuery marks the claimed or running reducer
// items of one relationship domain in the given partitions for one replay
// (#12724). A maintenance reopen replays only succeeded items, yet it clears
// the partition's owed row; an item that was mid-run when the evidence changed
// (a terraform_remote_state retraction) may have read the old evidence and
// would otherwise ACK succeeded on it with nothing left to reopen it. The
// flag hands that item to the migration 093/365 trigger
// (fact_work_items_enforce_cross_scope_required_replay), which converts its
// succeeded ACK back to pending so it re-resolves against the new evidence.
//
// The SET list names no status column (the trigger fires BEFORE UPDATE OF
// status) and leaves last_requeue_reason alone: the trigger stamps
// cross_scope_replay when it converts the ACK, and until then the item keeps
// the reason the wave's in-flight budget counts it by. Rows lock FOR UPDATE in
// work_item_id C order, the order every multi-row reducer locker uses, and an
// already-flagged item is skipped so a repeat pass neither locks nor rewrites
// it. Under Read Committed the lock rechecks the status quals, so an item
// whose ACK commits first drops out here and is listed as succeeded by the
// reopen statement that runs after this one. $1 domain, $2 scope ids, $3
// generation ids, $4 timestamp.
const flagInFlightRelationshipReplayQuery = `
UPDATE fact_work_items
SET cross_scope_replay_required = TRUE,
    updated_at = $4
WHERE work_item_id IN (
    SELECT work.work_item_id
    FROM fact_work_items AS work
    JOIN unnest($2::text[], $3::text[]) AS target(scope_id, generation_id)
      ON work.scope_id = target.scope_id
     AND work.generation_id = target.generation_id
    WHERE work.stage = 'reducer'
      AND work.domain = $1
      AND work.status IN ('claimed', 'running')
      AND NOT work.cross_scope_replay_required
    ORDER BY work.work_item_id COLLATE "C"
    FOR UPDATE OF work
)
`

// flagInFlightRelationshipReplay runs flagInFlightRelationshipReplayQuery for
// one relationship domain over partitions on database (the reopen
// transaction) and returns how many items it flagged. It must run before the
// statement that lists the domain's succeeded items for the same partitions,
// so an ACK that commits between the two is caught by one of them. An empty
// partition set sends nothing.
func flagInFlightRelationshipReplay(
	ctx context.Context,
	database db.Executor,
	domain string,
	partitions []backfill.ScopeGenerationPartition,
	now any,
) (int64, error) {
	if len(partitions) == 0 {
		return 0, nil
	}
	scopes, generations := partitionColumns(partitions)
	result, err := database.ExecContext(ctx, flagInFlightRelationshipReplayQuery, domain, scopes, generations, now)
	if err != nil {
		return 0, fmt.Errorf("flag in-flight %s work items for replay: %w", domain, err)
	}
	flagged, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("flag in-flight %s work items for replay: rows affected: %w", domain, err)
	}
	if flagged > 0 {
		slog.InfoContext(ctx, "maintenance reopen flagged in-flight relationship items for replay",
			slog.String(telemetry.MetricDimensionDomain, domain),
			slog.Int64("replay_flagged", flagged),
			slog.Int("partitions", len(partitions)),
		)
	}
	return flagged, nil
}

// clearReopenOwedInFlightReplay is targeted.Store.FlagInFlightReplay: the
// targeted reopen's flag over the partitions whose owed rows it clears.
func (s IngestionStore) clearReopenOwedInFlightReplay(
	ctx context.Context,
	tx db.Transaction,
	domain string,
	partitions []backfill.ScopeGenerationPartition,
) (int64, error) {
	return flagInFlightRelationshipReplay(ctx, tx, domain, partitions, s.now())
}

// prepareOwedRelationshipReopen reads one relationship domain's owed set and
// flags the in-flight items of those partitions, before the domain's
// succeeded listing runs. The returned owed set is the one the reopen wave
// plans with, so the wave clears only owed rows whose in-flight items this
// transaction already flagged; an owed row a concurrent pass inserts after
// this read stays owed for the next pass.
func (s IngestionStore) prepareOwedRelationshipReopen(
	ctx context.Context,
	domain string,
	report *maintenanceReopenOwedReport,
) ([]reopen.MaintenanceReopenOwedRow, error) {
	owed, err := s.listMaintenanceReopenOwed(ctx, domain)
	if err != nil {
		return nil, err
	}
	partitions := make([]backfill.ScopeGenerationPartition, len(owed))
	for i, row := range owed {
		partitions[i] = row.Partition
	}
	flagged, err := flagInFlightRelationshipReplay(ctx, s.database, domain, partitions, s.now())
	if err != nil {
		return nil, err
	}
	report.addReplayFlagged(flagged)
	return owed, nil
}
