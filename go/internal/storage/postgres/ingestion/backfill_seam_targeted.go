// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	"go.opentelemetry.io/otel/trace"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Targeted-engine seam wiring (#7794, #11615 labels): the parent-owned
// phase, queue, and memo-gate implementations the targeted engine runs
// through, plus the stable alias surface the rest of the tree consumes.
// ReopenSucceeded here stamps maintenance_reopen: every targeted and floor
// backfill path is a deferred-maintenance replay.

// backwardEvidencePhaseCommitted reports whether a partition owes cross-repo
// evidence reconciliation for the targeted pass.
func backwardEvidencePhaseCommitted(
	ctx context.Context,
	database db.ExecQueryer,
	partition backfill.ScopeGenerationPartition,
) (bool, error) {
	ready, found, err := phase.NewGraphProjectionPhaseStateStore(database).Lookup(ctx, phasecontract.PhaseKey{
		ScopeID:          partition.ScopeID,
		AcceptanceUnitID: partition.ScopeID,
		SourceRunID:      partition.GenerationID,
		GenerationID:     partition.GenerationID,
		Keyspace:         phasecontract.KeyspaceCrossRepoEvidence,
	}, phasecontract.PhaseBackwardEvidenceCommitted)
	if err != nil {
		return false, fmt.Errorf("read backward evidence phase for %q/%q: %w", partition.ScopeID, partition.GenerationID, err)
	}
	return found && ready, nil
}

// TargetedStore supplies the targeted engine with its existing parent-owned
// phase, queue, and same-pass memo-gate implementations, and the maintenance
// reopen owed seam (#11728 family 1b): RecordReopenOwed (site B in each
// evidence batch transaction; the pass calls site A itself before its memo
// publish) and ClearReopenOwed (the reopen transaction's delete). The shared
// backfillStore() stays without the seam, so bootstrap-index records nothing.
func (s IngestionStore) TargetedStore() targeted.Store {
	backfillStore := s.BackfillStore()
	backfillStore.RecordReopenOwed = s.recordMaintenanceReopenOwed
	return targeted.Store{
		Backfill:       backfillStore,
		PhaseCommitted: backwardEvidencePhaseCommitted,
		GateReopen: func(ctx context.Context, domain string, items []targeted.WorkItem,
			skipped map[backfill.ScopeGenerationPartition]struct{},
		) ([]string, int) {
			refs := make([]reopen.WorkItemRef, len(items))
			for i, item := range items {
				refs[i] = reopen.WorkItemRef{WorkItemID: item.WorkItemID, Partition: item.Partition}
			}
			gate := reopen.ApplyReopenPartitionMemoGate(ctx, domain, refs, skipped, nil)
			ids := make([]string, len(gate.ToReopen))
			for i, item := range gate.ToReopen {
				ids[i] = item.WorkItemID
			}
			return ids, len(gate.Skipped)
		},
		ReopenSucceeded: func(ctx context.Context, tx db.Transaction, workItemID string) (bool, error) {
			// Targeted and floor backfill reopens are deferred-maintenance
			// replays (#11615 decision 6).
			queue := reducerqueue.NewReducerQueue(tx, "", 0)
			queue.Now = s.Now
			return queue.ReopenSucceeded(ctx, workItemID, telemetry.RequeueReasonMaintenanceReopen)
		},
		ReopenSucceededBatch: func(ctx context.Context, tx db.Transaction, workItemIDs []string) (int64, error) {
			// Ordered set-based reopen preserving Lock-Order Rule L1 (#11942 Stage 2A).
			queue := reducerqueue.NewReducerQueue(tx, "", 0)
			queue.Now = s.Now
			return queue.ReopenSucceededBatch(ctx, workItemIDs, telemetry.RequeueReasonMaintenanceReopen)
		},
		ClearReopenOwed:    clearMaintenanceReopenOwed,
		FlagInFlightReplay: s.clearReopenOwedInFlightReplay,
		CorrelationDomains: CrossScopeCorrelationReopenDomains(),
		Queries:            TargetedProductionQueries(),
		InboundBudget:      backfill.RelationshipFactLoadBudget{MaxBytes: targeted.DefaultInboundBudgetBytes},
	}
}

// TargetedProductionQueries returns the production reopen query set for targeted maintenance.
func TargetedProductionQueries() targeted.Queries {
	queries := targeted.ProductionQueries
	queries.Shipped.ContainerImageIdentity = reopen.ListContainerIdentityReopenCandidatesQuery
	queries.ContainerImageIdentity = targeted.DeriveQueryAtMarker(
		reopen.ListContainerIdentityReopenCandidatesQuery,
		targeted.CorrelationReopenStageMarker,
		targeted.CorrelationReopenPartitionConjunct,
	)
	queries.Shipped.KubernetesCorrelationMaterialization = reopen.ListKubernetesCorrelationReopenCandidatesQuery
	queries.KubernetesCorrelationMaterialization = targeted.DeriveQueryAtMarker(
		reopen.ListKubernetesCorrelationReopenCandidatesQuery,
		targeted.CorrelationReopenStageMarker,
		targeted.CorrelationReopenPartitionConjunct,
	)
	queries.Shipped.KubernetesTopologyMaterialization = reopen.ListKubernetesTopologyReopenCandidatesQuery
	queries.KubernetesTopologyMaterialization = targeted.DeriveQueryAtMarker(
		reopen.ListKubernetesTopologyReopenCandidatesQuery,
		targeted.CorrelationReopenStageMarker,
		targeted.CorrelationReopenPartitionConjunct,
	)
	return queries
}

// RunDeferredRelationshipMaintenanceForPartitions runs the exact
// partition-scoped maintenance engine for the owed partitions.
func (s IngestionStore) RunDeferredRelationshipMaintenanceForPartitions(
	ctx context.Context, tracer trace.Tracer, instruments *telemetry.Instruments, owed []OwedPartition,
) (TargetedMaintenanceResult, error) {
	return s.TargetedStore().RunDeferredRelationshipMaintenanceForPartitions(ctx, tracer, instruments, owed)
}

// OwedPartition names one activation obligation's scope and generation.
type OwedPartition = targeted.OwedPartition

// TargetedMaintenanceResult reports one targeted pass.
type TargetedMaintenanceResult = targeted.TargetedMaintenanceResult

// TargetedMaintenanceError is a stable typed refusal.
type TargetedMaintenanceError = targeted.TargetedMaintenanceError

// TargetedMaintenanceOutcomeKind names a per-owed result.
type TargetedMaintenanceOutcomeKind = targeted.TargetedMaintenanceOutcomeKind

// TargetedMaintenanceOutcome pairs an owed partition with its result.
type TargetedMaintenanceOutcome = targeted.TargetedMaintenanceOutcome

const (
	// TargetedMaintenancePublished reports a committed phase.
	TargetedMaintenancePublished = targeted.TargetedMaintenancePublished
	// TargetedMaintenanceNotActive reports a superseded generation.
	TargetedMaintenanceNotActive = targeted.TargetedMaintenanceNotActive
	// TargetedMaintenanceInapplicable reports a partition no pass can publish.
	TargetedMaintenanceInapplicable = targeted.TargetedMaintenanceInapplicable
	// TargetedMaintenanceRetry reports an active partition still awaiting a phase.
	TargetedMaintenanceRetry = targeted.TargetedMaintenanceRetry
)

var (
	// ErrTargetedMaintenanceCatalogChanged refuses a stale catalog.
	ErrTargetedMaintenanceCatalogChanged = targeted.ErrTargetedMaintenanceCatalogChanged
	// ErrTargetedMaintenanceNoMemoBaseline refuses an absent baseline.
	ErrTargetedMaintenanceNoMemoBaseline = targeted.ErrTargetedMaintenanceNoMemoBaseline
	// ErrTargetedMaintenanceClosureTooDeep refuses an unsettled closure.
	ErrTargetedMaintenanceClosureTooDeep = targeted.ErrTargetedMaintenanceClosureTooDeep
	// ErrTargetedMaintenanceInapplicable identifies an impossible phase.
	ErrTargetedMaintenanceInapplicable = targeted.ErrTargetedMaintenanceInapplicable
	// ErrTargetedMaintenanceNotActive identifies a superseded generation.
	ErrTargetedMaintenanceNotActive = targeted.ErrTargetedMaintenanceNotActive
	// ErrTargetedMaintenanceRetry identifies a phase still owed.
	ErrTargetedMaintenanceRetry = targeted.ErrTargetedMaintenanceRetry
)

// TargetedMaintenanceReasons returns the sorted closed error-label set.
func TargetedMaintenanceReasons() []string { return targeted.TargetedMaintenanceReasons() }

// TargetedMaintenanceReason maps an error to its stable label.
func TargetedMaintenanceReason(err error) string { return targeted.TargetedMaintenanceReason(err) }
