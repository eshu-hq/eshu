// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// WorkItem identifies a succeeded reducer item and its owning partition.
type WorkItem struct {
	WorkItemID string
	Partition  backfill.ScopeGenerationPartition
}

// Store owns the targeted pass and receives parent-owned collaborators through
// narrow callbacks. Each callback uses the database or transaction supplied by
// this pass, so the transaction and lock lifetime remain here. The pass
// rejects missing callbacks, reopen queries, or correlation domains before
// starting telemetry or database work.
type Store struct {
	Backfill        backfill.Store
	PhaseCommitted  func(context.Context, db.ExecQueryer, backfill.ScopeGenerationPartition) (bool, error)
	GateReopen      func(context.Context, string, []WorkItem, map[backfill.ScopeGenerationPartition]struct{}) ([]string, int)
	ReopenSucceeded func(context.Context, db.Transaction, string) (bool, error)
	// ReopenSucceededBatch, when set, reopens one domain's sorted work item
	// ids in ordered set-based batches preserving Lock-Order Rule L1 (#11942
	// Stage 2A). Production wiring sets it; hand-built tests may supply only
	// ReopenSucceeded.
	ReopenSucceededBatch func(context.Context, db.Transaction, []string) (int64, error)
	// ClearReopenOwed deletes the maintenance reopen owed rows (#11728) of
	// one relationship domain for partitions, sorted by (scope_id,
	// generation_id), on the reopen transaction. The reopen calls it once per
	// relationship domain, after that domain's fact_work_items updates, with
	// the affected partitions the memo gate did not gate out: their replay
	// commits with the delete. It must only delete, never insert. Nil sends
	// no owed statement; a pass whose Backfill.RecordReopenOwed is set must
	// set it too (validatePassConfig), or its owed rows would never clear.
	ClearReopenOwed func(ctx context.Context, tx db.Transaction, domain string, partitions []backfill.ScopeGenerationPartition) error
	// FlagInFlightReplay marks the claimed or running items of one
	// relationship domain in partitions for one replay (#12724), on the
	// reopen transaction, and returns how many it flagged. The reopen calls it
	// once per relationship domain, before that domain's succeeded listing,
	// with the same partitions ClearReopenOwed clears: an item mid-run on the
	// old evidence then re-runs when it ACKs instead of losing its replay with
	// the owed row. A store that sets ClearReopenOwed must set it too.
	FlagInFlightReplay func(ctx context.Context, tx db.Transaction, domain string, partitions []backfill.ScopeGenerationPartition) (int64, error)
	CorrelationDomains []string
	Queries            Queries
	// InboundBudget bounds each partition of the anchor-scoped inbound fact
	// stream the closure runs (backfill.StreamAnchorScopedRelationshipFactsByPartition).
	// A zero value is unbounded. Set it to fail the pass loudly when any single
	// partition's inbound load exceeds the byte cap instead of OOM-killing the
	// reducer (#9781, #12941). It is a per-pass bound, not shared state, so it
	// never serializes workers.
	InboundBudget backfill.RelationshipFactLoadBudget
}
