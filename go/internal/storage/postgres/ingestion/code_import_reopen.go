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

// ReopenCodeImportRepoEdgeWorkItems replays succeeded code_import_repo_edge
// reducer work items after deferred maintenance. The code-import projection
// resolves an import to its owning repository through the cross-scope
// package-registry owner index (package_registry.package +
// reducer_package_ownership_correlation, loaded by
// FactStore.ListActivePackageOwnershipFacts). A projection that ran before those
// ownership facts landed resolved no owner and stayed retracted; replaying it
// once the facts are present lets the cross-repo DEPENDS_ON edge form. This
// mirrors ReopenDeploymentMappingWorkItems — the same after-the-fact dependency
// the deployment_mapping reopen handles, including the same partition-memo
// reopen gate (issue #4770) and public-signature stability rationale
// documented on ReopenDeploymentMappingWorkItems — and is likewise idempotent.
//
// This is a thin public wrapper over reopenCodeImportRepoEdgeWorkItemsWithSkipSet
// with a nil skip-set; see ReopenDeploymentMappingWorkItems's doc comment for
// why the public signature stays stable and why nil means reopen-all here.
func (s IngestionStore) ReopenCodeImportRepoEdgeWorkItems(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) error {
	// Standalone one-shot: the store runs autocommit, so each statement
	// committed as it ran and emission here is post-commit by construction.
	transitioned, err := s.reopenCodeImportRepoEdgeWorkItemsWithSkipSet(ctx, tracer, instruments, nil)
	if err != nil {
		return err
	}
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonMaintenanceReopen, transitioned)
	return nil
}

// reopenCodeImportRepoEdgeWorkItemsWithSkipSet is
// ReopenCodeImportRepoEdgeWorkItems's implementation, gated by
// skippedPartitions exactly as reopenDeploymentMappingWorkItemsWithSkipSet is
// gated: a non-nil skippedPartitions gates solely on set membership; a nil
// skippedPartitions reopens every candidate unconditionally, safe for a
// standalone call (e.g. bootstrap-index) with no same-pass skip-set to offer.
func (s IngestionStore) reopenCodeImportRepoEdgeWorkItemsWithSkipSet(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
) (int64, error) {
	return s.reopenCodeImportRepoEdgeWorkItemsWithReport(ctx, tracer, instruments, skippedPartitions, nil)
}

// reopenCodeImportRepoEdgeWorkItemsWithReport is the implementation behind
// reopenCodeImportRepoEdgeWorkItemsWithSkipSet. report, when non-nil, collects the
// domain's post-pass owed state for the caller to record after its commit
// (#11728); the maintenance transaction passes one, direct callers pass nil.
func (s IngestionStore) reopenCodeImportRepoEdgeWorkItemsWithReport(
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
		ctx, span = tracer.Start(ctx, "bootstrap.reopen_code_import_repo_edge")
		defer span.End()
	}

	var reopened, skippedByMemo, parkedByBreaker int
	reopenBlock := backfill.StartBlock(ctx, tracer, instruments, backfill.BlockReopen)
	defer func() {
		attrs := backfill.ReopenBlockAttrs("code_import_repo_edge", reopened, skippedByMemo)
		if parkedByBreaker > 0 {
			attrs = append(attrs, backfill.IntAttr("parked_by_breaker", parkedByBreaker))
		}
		reopenBlock.End(err, attrs...)
	}()

	// #12724: on the periodic pass, read the owed set and flag its
	// in-flight items for replay before listing the succeeded ones.
	var owed []reopen.MaintenanceReopenOwedRow
	if skippedPartitions != nil {
		if owed, err = s.prepareOwedRelationshipReopen(ctx, "code_import_repo_edge", report); err != nil {
			return 0, err
		}
	}
	items, err := listSucceededCodeImportRepoEdgeWorkItems(ctx, s.database)
	if err != nil {
		return 0, err
	}
	gateResult := reopen.ApplyReopenPartitionMemoGate(ctx, "code_import_repo_edge", items, skippedPartitions, instruments)
	skippedByMemo = len(gateResult.Skipped)

	// Bounded reopen wave over the durable owed set (#11593 storm bound,
	// #11728 owed set): see ingestion_reopen_circuit_breaker.go. A nil
	// skip-set is a standalone one-shot, never a periodic pass, so it
	// reopens every candidate and never touches the owed set.
	result, err := s.applyRelationshipDomainReopen(ctx, "code_import_repo_edge", items, gateResult, skippedPartitions, owed, instruments, report)
	if err != nil {
		return 0, err
	}
	reopened, parkedByBreaker = result.Reopened, result.Parked

	if instruments != nil {
		instruments.CodeImportRepoEdgeReopened.Add(ctx, int64(reopened))
	}
	log.Printf(
		"code_import_repo_edge_reopened count=%d skipped_by_memo=%d parked_by_breaker=%d owed_replayed=%d owed_total=%d",
		reopened, len(gateResult.Skipped), parkedByBreaker, result.OwedReplayed, result.OwedTotal,
	)

	return result.Transitioned, nil
}

func listSucceededCodeImportRepoEdgeWorkItems(
	ctx context.Context,
	queryer db.Queryer,
) ([]reopen.WorkItemRef, error) {
	rows, err := queryer.QueryContext(ctx, listSucceededCodeImportRepoEdgeWorkItemsQuery)
	if err != nil {
		return nil, fmt.Errorf("list succeeded code_import_repo_edge work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]reopen.WorkItemRef, 0)
	for rows.Next() {
		var item reopen.WorkItemRef
		if err := rows.Scan(&item.WorkItemID, &item.Partition.ScopeID, &item.Partition.GenerationID); err != nil {
			return nil, fmt.Errorf("scan succeeded code_import_repo_edge work item: %w", err)
		}
		if strings.TrimSpace(item.WorkItemID) == "" {
			continue
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list succeeded code_import_repo_edge work items: %w", err)
	}
	return items, nil
}
