// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// RunDeferredRelationshipMaintenance runs the ingester's relationship backfill
// and then ONE reopen transaction covering everything the pass replays:
// deployment_mapping, code_import_repo_edge, and every domain in
// CrossScopeCorrelationReopenDomains. The backfill commits in bounded
// per-repository-batch transactions that each hold only their own repositories'
// exclusive maintenance locks, and the reopen runs in its own transaction. No
// step holds a fleet-wide lock, so a stall on one repository batch blocks only
// that batch's repositories; generation commits take the matching per-repository
// shared lock and wait only for maintenance touching their own repository.
//
// The reopen is not free and the pre-change baseline for its correlation half
// was zero: at 900 scopes x 25 generations it reopens one work item per active
// scope per correlation domain, one client round-trip each. See
// listSucceededReducerWorkItemsByDomainQuery and
// TestCorrelationReopenPerDrainCostProof for the measured cost and the bound
// that keeps it O(active scopes) rather than O(active scopes x generations).
//
// Unlike bootstrap-index's runPipelined, this pass has no projector-drain
// quiescence point, so it runs a single backfill: a generation activated
// after this pass's snapshot gets its phase from the NEXT periodic pass
// (#6184). The fail-closed resolution deferrals bridge the gap by retrying
// without consuming the retry budget, and supersession terminalizes items
// whose generation is no longer active, so no stranded generation retries
// forever.
func (s IngestionStore) RunDeferredRelationshipMaintenance(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) error {
	if s.beginner == nil {
		return fmt.Errorf("transaction beginner is required")
	}
	// Call the skip-set-returning variant directly (not the public
	// BackfillAllRelationshipEvidence wrapper) so this same stack frame can
	// thread the pass's own read-side skip decision straight into the reopen
	// step below, in memory, rather than letting the reopen gate re-derive it
	// from a memo table the backfill above has already written fresh rows
	// into (issue #4770 P1). See backfillAllRelationshipEvidence's doc comment.
	//
	// This pass records the owed set from the backfill (#11728 F2): the
	// engine owes every partition it may publish before the fan-in writes any
	// memo row, so a reopen transaction that fails after the memo commits
	// leaves the replay owed for the next pass. The shared backfillStore()
	// leaves the seam nil, so bootstrap-index records nothing; the targeted
	// pass sets the same seam on its own copy in targetedStore() (#11728
	// family 1b), and this pass's wave replays what it owes.
	backfillStore := s.BackfillStore()
	backfillStore.RecordReopenOwed = s.recordMaintenanceReopenOwed
	skippedPartitions, err := backfillStore.RunAllRelationshipEvidence(ctx, tracer, instruments)
	if err != nil {
		return err
	}
	// The engine returns a nil skip-set whenever its memo gate never ran: a
	// memo lookup error, zero active partitions, no catalog anchor, or no
	// queryer. Nil is the standalone one-shot contract (reopen every
	// candidate, never touch the owed set), which would exempt exactly the
	// passes whose redundancy signal is broken from the storm bound (#11593).
	// This periodic pass has a loop behind it, so "the gate proved nothing
	// redundant" is an authoritative empty set: every candidate is a miss and
	// the bounded wave and owed set apply. Bootstrap-index keeps nil because
	// it never goes through this method.
	if skippedPartitions == nil {
		skippedPartitions = map[backfill.ScopeGenerationPartition]struct{}{}
	}
	// One reopen transaction replays deployment_mapping, code_import_repo_edge,
	// and the cross-scope correlation domains. The first two share the same
	// after-the-fact dependency (cross-scope evidence committed by the backfill
	// above); the correlation domains wait on a different signal entirely and
	// are reopened for the reason documented on
	// crossScopeCorrelationReopenDomains.
	return s.reopenMaintenanceWorkItemsInTransaction(ctx, tracer, instruments, skippedPartitions)
}

// reopenMaintenanceWorkItemsInTransaction runs every corpus-wide reopen this
// maintenance pass owes in ONE transaction. Reopen is not partitioned by
// repository, so it takes no per-repository maintenance lock; it commits
// independently of the per-batch evidence writes. Reopen is idempotent, so a
// re-run after partial maintenance failure converges to the same queue state.
//
// One transaction, not one per domain group, for two reasons. The queue state a
// pass produces is then all-or-nothing: a partial reopen (deployment_mapping
// pending, the correlation chain not) never becomes observable, and a failure
// mid-pass leaves the queue exactly as the previous pass left it for the next
// drain to retry. And the added lock scope is the same kind already held —
// row locks on fact_work_items rows in status 'succeeded', which the reducer
// claim path never selects (it claims status IN ('pending', 'retrying',
// 'claimed', 'running') — claimReducerWorkBatchQuery in
// reducer_queue_batch_query.go) — so widening the statement set does not widen
// the lock class or block a claim.
//
// skippedPartitions is RunDeferredRelationshipMaintenance's same-pass backfill
// skip-set (issue #4770 P1), threaded straight into the two relationship-domain
// reopens below in memory rather than re-derived from the memo table. It is
// deliberately NOT applied to the correlation reopen: that skip-set records
// which partitions committed no new BACKWARD EVIDENCE this pass, which says
// nothing about whether a producer scope's generation activated — the signal
// the correlation domains actually wait on. Gating them on it would skip
// exactly the replay the activation race needs.
func (s IngestionStore) reopenMaintenanceWorkItemsInTransaction(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
) error {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin deferred maintenance reopen transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	reopenStore := NewIngestionStore(tx)
	reopenStore.Now = s.Now
	reopenStore.Logger = s.Logger
	// #11615: accumulate actually-transitioned rows across the three reopen
	// loops and emit the per-reason counter once, after the commit below,
	// so a rolled-back pass never counts.
	var transitioned int64
	// #11728: each relationship domain's post-pass owed state, recorded
	// after the commit below like the per-reason counter.
	var owedReport maintenanceReopenOwedReport
	if n, err := reopenStore.reopenDeploymentMappingWorkItemsWithReport(ctx, tracer, instruments, skippedPartitions, &owedReport); err != nil {
		return err
	} else {
		transitioned += n
	}
	// Replay code_import_repo_edge in the same transaction: it shares the
	// after-the-fact dependency on cross-scope evidence and must re-run once that
	// evidence is committed, just like deployment_mapping.
	if n, err := reopenStore.reopenCodeImportRepoEdgeWorkItemsWithReport(ctx, tracer, instruments, skippedPartitions, &owedReport); err != nil {
		return err
	} else {
		transitioned += n
	}
	// Replay the cross-scope correlation chain in the same transaction. Before
	// this call the ingester replayed only the two relationship domains above,
	// so container_image_identity, ci_cd_run_correlation, and
	// supply_chain_impact were reopened solely by eshu-bootstrap-index: a
	// decision that lost the cross-scope activation race kept its empty-join
	// output forever under normal ingestion, and the golden-corpus gate — which
	// drives eshu-bootstrap-index for its maintenance passes — stayed green over
	// that gap.
	if n, err := reopenStore.ReopenSucceededReducerWorkItems(
		ctx, tracer, instruments, CrossScopeCorrelationReopenDomains(),
	); err != nil {
		return err
	} else {
		transitioned += n
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit deferred maintenance reopen transaction: %w", err)
	}
	committed = true
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonMaintenanceReopen, transitioned)
	owedReport.record(ctx, instruments)
	return nil
}

// ReopenDeploymentMappingWorkItems replays succeeded deployment_mapping work
// items after deferred backward evidence is committed.
//
// This is a thin public wrapper over reopenDeploymentMappingWorkItemsWithSkipSet
// with a nil skip-set, keeping this method's signature unchanged for
// bootstrap-index's bootstrapCommitter interface. A nil skip-set means
// REOPEN EVERY CANDIDATE UNCONDITIONALLY (see applyReopenPartitionMemoGate's
// doc comment) — the safe default for any one-shot/standalone caller,
// including bootstrap-index, which calls BackfillAllRelationshipEvidence and
// this method as separate phases with other work in between
// (MaterializeIaCReachability, a projector drain wait), through a
// value-receiver interface, so it has no same-pass skip-set to offer.
// RunDeferredRelationshipMaintenance calls
// reopenDeploymentMappingWorkItemsWithSkipSet directly with the real
// same-pass skip-set instead of going through this wrapper, which gates only
// on that set's membership (issue #4770/#4816 same-pass optimization).
func (s IngestionStore) ReopenDeploymentMappingWorkItems(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) error {
	// Standalone one-shot: the store runs autocommit, so each statement
	// committed as it ran and emission here is post-commit by construction.
	transitioned, err := s.reopenDeploymentMappingWorkItemsWithSkipSet(ctx, tracer, instruments, nil)
	if err != nil {
		return err
	}
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonMaintenanceReopen, transitioned)
	return nil
}

// reopenDeploymentMappingWorkItemsWithSkipSet is
// ReopenDeploymentMappingWorkItems's implementation, gated by skippedPartitions
// — the set of (scope_id, generation_id) partitions this SAME maintenance
// pass's backfill step itself skipped (see applyReopenPartitionMemoGate's doc
// comment for why this must be a same-pass in-memory set). A nil
// skippedPartitions reopens every candidate unconditionally; a non-nil
// skippedPartitions gates solely on set membership.
func (s IngestionStore) reopenDeploymentMappingWorkItemsWithSkipSet(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
) (int64, error) {
	return s.reopenDeploymentMappingWorkItemsWithReport(ctx, tracer, instruments, skippedPartitions, nil)
}

// reopenDeploymentMappingWorkItemsWithReport is the implementation behind
// reopenDeploymentMappingWorkItemsWithSkipSet. report, when non-nil, collects the
// domain's post-pass owed state for the caller to record after its commit
// (#11728); the maintenance transaction passes one, direct callers pass nil.
func (s IngestionStore) reopenDeploymentMappingWorkItemsWithReport(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
	report *maintenanceReopenOwedReport,
) (transitioned int64, err error) {
	if s.database == nil {
		return 0, fmt.Errorf("ingestion store db is required")
	}
	ctx = wake.WithTxCoalescer(ctx)

	if tracer != nil {
		var span trace.Span
		ctx, span = tracer.Start(ctx, "bootstrap.reopen_deployment_mapping")
		defer span.End()
	}

	var reopened, skippedByMemo, parkedByBreaker int
	reopenBlock := backfill.StartBlock(ctx, tracer, instruments, backfill.BlockReopen)
	defer func() {
		attrs := backfill.ReopenBlockAttrs("deployment_mapping", reopened, skippedByMemo)
		if parkedByBreaker > 0 {
			attrs = append(attrs, backfill.IntAttr("parked_by_breaker", parkedByBreaker))
		}
		reopenBlock.End(err, attrs...)
	}()

	// #12724: on the periodic pass, read the owed set and flag its
	// in-flight items for replay before listing the succeeded ones.
	var owed []reopen.MaintenanceReopenOwedRow
	if skippedPartitions != nil {
		if owed, err = s.prepareOwedRelationshipReopen(ctx, "deployment_mapping", report); err != nil {
			return 0, err
		}
	}
	items, err := listSucceededDeploymentMappingWorkItems(ctx, s.database)
	if err != nil {
		return 0, err
	}
	gateResult := reopen.ApplyReopenPartitionMemoGate(ctx, "deployment_mapping", items, skippedPartitions, instruments)
	skippedByMemo = len(gateResult.Skipped)

	// Bounded reopen wave over the durable owed set (#11593 storm bound,
	// #11728 owed set): see ingestion_reopen_circuit_breaker.go. A nil
	// skip-set is a standalone one-shot, never a periodic pass, so it
	// reopens every candidate and never touches the owed set.
	result, err := s.applyRelationshipDomainReopen(ctx, "deployment_mapping", items, gateResult, skippedPartitions, owed, instruments, report)
	if err != nil {
		return 0, err
	}
	reopened, parkedByBreaker = result.Reopened, result.Parked

	if instruments != nil {
		instruments.DeploymentMappingReopened.Add(ctx, int64(reopened))
	}
	log.Printf(
		"deployment_mapping_reopened count=%d skipped_by_memo=%d parked_by_breaker=%d owed_replayed=%d owed_total=%d",
		reopened, len(gateResult.Skipped), parkedByBreaker, result.OwedReplayed, result.OwedTotal,
	)

	return result.Transitioned, nil
}

func listSucceededDeploymentMappingWorkItems(
	ctx context.Context,
	queryer db.Queryer,
) ([]reopen.WorkItemRef, error) {
	rows, err := queryer.QueryContext(ctx, listSucceededDeploymentMappingWorkItemsQuery)
	if err != nil {
		return nil, fmt.Errorf("list succeeded deployment_mapping work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]reopen.WorkItemRef, 0)
	for rows.Next() {
		var item reopen.WorkItemRef
		if err := rows.Scan(&item.WorkItemID, &item.Partition.ScopeID, &item.Partition.GenerationID); err != nil {
			return nil, fmt.Errorf("scan succeeded deployment_mapping work item: %w", err)
		}
		if strings.TrimSpace(item.WorkItemID) == "" {
			continue
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list succeeded deployment_mapping work items: %w", err)
	}
	return items, nil
}
