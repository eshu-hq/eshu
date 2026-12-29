// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// targetedMaintenanceSkipSet is the same-pass memo-hit set over every
// partition the pass loads or reopens. Loaded partitions take the decision the
// fact loader already made; affected partitions that were not loaded are
// looked up through the same backfill.ApplyDeferredPartitionMemoGate before any memo
// row of this pass is written. A gate failure in either place yields nil,
// which reopens every relationship-domain candidate, and is logged with the
// same event the whole pass uses.
func (s Store) targetedMaintenanceSkipSet(
	ctx context.Context,
	fingerprint string,
	loadSkipped map[backfill.ScopeGenerationPartition]struct{},
	load map[backfill.ScopeGenerationPartition]struct{},
	affected map[backfill.ScopeGenerationPartition]struct{},
) map[backfill.ScopeGenerationPartition]struct{} {
	if loadSkipped == nil {
		return nil
	}
	skipped := make(map[backfill.ScopeGenerationPartition]struct{}, len(loadSkipped))
	for partition := range loadSkipped {
		skipped[partition] = struct{}{}
	}
	unloaded := make(map[backfill.ScopeGenerationPartition]struct{})
	for partition := range affected {
		if _, ok := load[partition]; !ok {
			unloaded[partition] = struct{}{}
		}
	}
	if len(unloaded) == 0 {
		return skipped
	}
	gate, err := backfill.ApplyDeferredPartitionMemoGate(
		ctx, backfill.NewDeferredBackfillPartitionMemoStore(s.Backfill.DB), sortedPartitions(unloaded), fingerprint, nil)
	if err != nil {
		log.Printf("deferred_backfill_partition_memo_gate_failed error=%q partitions=%d falling_back=true path=targeted",
			err, len(unloaded))
		return nil
	}
	for _, partition := range gate.Skipped {
		skipped[partition] = struct{}{}
	}
	return skipped
}

// targetedWriteResult is what writeTargetedMaintenanceEvidence committed.
type targetedWriteResult struct {
	// Published counts the phase rows the fan-in published.
	Published int
	// Skipped is the pass-start memo-hit set revised by the rows the batches
	// actually inserted (issue #7636): the partitions whose backward
	// evidence this pass provably did not change. A nil input stays nil.
	Skipped map[backfill.ScopeGenerationPartition]struct{}
	// OwedRecorded and OwedSeconds are site A's partitions and wall time
	// (#11728 family 1b); zero when Backfill.RecordReopenOwed is nil.
	OwedRecorded int
	OwedSeconds  float64
}

// writeTargetedMaintenanceEvidence commits the affected repositories' evidence
// in bounded per-repository batches with the repo-bounded under-lock read, and
// then publishes readiness and memo rows through the unchanged fan-in, which
// runs only after every batch of this pass committed. Shared instruments are
// off: the targeted pass has its own (see recordTargetedMaintenance).
//
// skipped is the pass-start memo-hit set. It is revised with the rows the
// batches actually inserted before the publish, and then site A
// (backfill.Store.RecordReopenOwedBeforeFanIn, #11728 family 1b) owes a
// reopen replay for every contributing partition outside the revised set
// (every contributing partition when it is nil) before any memo row of this
// pass commits. A site A error returns before the publish, so no memo row is
// written. Site B, in each batch transaction, is the engine's own once
// Backfill.RecordReopenOwed is set.
func (s Store) writeTargetedMaintenanceEvidence(
	ctx context.Context,
	closure targetedMaintenanceClosure,
	evidenceBySourceRepo map[string][]relationships.EvidenceFact,
	snapshot map[string]string,
	catalogFingerprint string,
	skipped map[backfill.ScopeGenerationPartition]struct{},
) (targetedWriteResult, error) {
	repoIDs := make([]string, 0, len(closure.affectedRepos))
	for repoID := range closure.affectedRepos {
		repoIDs = append(repoIDs, repoID)
	}
	if len(repoIDs) == 0 {
		return targetedWriteResult{Skipped: backfill.ExcludePartitionsWithNewEvidence(skipped, nil)}, nil
	}
	sort.Strings(repoIDs)
	batchSize := s.Backfill.BatchSize
	if batchSize <= 0 {
		batchSize = backfill.DeferredMaintenanceRepoBatchSize
	}
	bounds := make([][2]int, 0, (len(repoIDs)+batchSize-1)/batchSize)
	for start := 0; start < len(repoIDs); start += batchSize {
		bounds = append(bounds, [2]int{start, min(start+batchSize, len(repoIDs))})
	}
	workers := max(s.Backfill.Workers, 1)
	workers = min(workers, len(bounds))

	contributions, insertedRows, err := s.Backfill.RunDeferredBackfillBatchesWith(
		ctx, repoIDs, bounds, workers, evidenceBySourceRepo, snapshot, nil,
		loadActiveRepositoryGenerationsForRepos,
	)
	if err != nil {
		return targetedWriteResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return targetedWriteResult{}, fmt.Errorf("partition-scoped maintenance canceled before readiness publication: %w", err)
	}
	// Revise the pass-start memo-hit set with what the backfill actually
	// wrote: a skipped partition that received new evidence this pass must
	// reopen (issue #7636). A nil skipped (gate failure) stays nil, keeping
	// the reopen-all fallback. The revision runs before the publish because
	// site A owes exactly the partitions outside it.
	result := targetedWriteResult{Skipped: backfill.ExcludePartitionsWithNewEvidence(skipped, insertedRows)}
	owedStart := time.Now()
	result.OwedRecorded, err = s.Backfill.RecordReopenOwedBeforeFanIn(ctx, contributions, result.Skipped)
	result.OwedSeconds = time.Since(owedStart).Seconds()
	if err != nil {
		return result, err
	}
	if result.Published, err = s.Backfill.PublishDeferredBackfillPartitions(ctx, contributions, snapshot, catalogFingerprint, workers, nil); err != nil {
		return result, err
	}
	return result, nil
}

// ReopenTargetedMaintenanceWorkItems reopens, in ONE transaction, the
// succeeded reducer work items of the exact affected partitions: the
// deployment_mapping and code_import_repo_edge items gated by the same-pass
// memo-hit set, and every CrossScopeCorrelationReopenDomains item NOT gated by
// it (see reopenMaintenanceWorkItemsInTransaction for why). Each listing is the
// whole pass's shipped listing AND an exact-partition predicate.
//
// The correlation reopen is partition-scoped on purpose: the fleet-wide replay
// of those domains stays on the epoch whole pass and is not part of the
// activation obligation (#7584). An empty affected set is a no-op. Otherwise
// incomplete reopen configuration is rejected before the transaction begins.
//
// Owed rows (#11728 family 1b): after each relationship domain's
// fact_work_items updates, ClearReopenOwed deletes that domain's owed rows
// for the affected partitions the memo gate did not gate out (every affected
// partition when skipped is nil), so a replay and the delete of its debt
// commit together and a rollback keeps both. A gated-out partition keeps its
// owed rows for the whole pass's wave.
//
// Lock order. This transaction and the whole pass's reopen transaction
// (reopenMaintenanceWorkItemsInTransaction in the root package) update the
// same fact_work_items rows and the same owed rows, so they take those locks
// in one order. The lock-order rules are defined on runMaintenanceReopenWave
// and maintenanceReopenOwedDomains in the root ingestion_reopen_owed.go:
//
//   - L1: per domain (both relationship and correlation domains), the
//     fact_work_items updates come first, in canonical work item id order, and
//     for relationship domains the owed statements come last. A relationship
//     domain's fact_work_items updates are two sorted statements: the
//     in-flight replay flag (FlagInFlightReplay, #12724) over claimed/running
//     rows, then the succeeded reopen. The two lock disjoint statuses, and a
//     row moves between them only through an ACK or a claim that needs the
//     row lock, so the pair cannot close a cycle with another reopen. Each update is
//     one single-row UPDATE by work_item_id, so the row lock order is the
//     statement order. The whole pass sorts its admitted relationship items
//     (planMaintenanceReopenWave) and its listed correlation items
//     (reopenCorrelationDomain) by work item id; this pass sorts every domain's
//     output the same way via sortedWorkItemIDs. Listing order is updated_at
//     order, and on two shared rows whose updated_at order is reversed or flips
//     between snapshots it would form a two-row lock cycle, 40P01.
//   - L2: deployment_mapping before code_import_repo_edge, then the
//     correlation domains in CorrelationDomains order, which the root wiring
//     sets to the whole pass's CrossScopeCorrelationReopenDomains.
//   - L3: the owed INSERT before the owed DELETE. This transaction sends no
//     owed insert, so it holds trivially. The delete's locking subquery takes
//     the owed row locks in primary-key order and never waits on an owed
//     writer's uncommitted insert, which its snapshot does not see.
func (s Store) ReopenTargetedMaintenanceWorkItems(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	affected []backfill.ScopeGenerationPartition,
	skipped map[backfill.ScopeGenerationPartition]struct{},
) (map[string]int, error) {
	reopened := make(map[string]int)
	// #11615: actually-transitioned rows for the per-reason counter, emitted
	// after the commit below. replayFlagged counts in-flight items flagged
	// for replay (#12724), emitted under the cross_scope_replay reason.
	var transitioned, replayFlagged int64
	if len(affected) == 0 {
		return reopened, nil
	}
	if err := s.validateReopenConfig(); err != nil {
		return nil, err
	}
	if tracer != nil {
		var span trace.Span
		ctx, span = tracer.Start(ctx, "bootstrap.reopen_targeted_work_items")
		defer span.End()
	}
	tx, err := s.Backfill.Beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin partition-scoped reopen transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	ungated := partitionsOutside(affected, skipped)
	for _, relationship := range []struct {
		domain string
		query  string
	}{
		{"deployment_mapping", s.Queries.DeploymentMapping},
		{"code_import_repo_edge", s.Queries.CodeImportRepoEdge},
	} {
		block := startTargetedReopenBlock(ctx, tracer)
		// #12724: flag the in-flight items of the partitions whose owed rows
		// this domain clears, before the succeeded listing, so an item mid-run
		// on the old evidence re-runs when it ACKs.
		if s.FlagInFlightReplay != nil && len(ungated) > 0 {
			flagged, err := s.FlagInFlightReplay(ctx, tx, relationship.domain, ungated)
			if err != nil {
				endTargetedReopenBlock(block, err, relationship.domain, 0, 0)
				return nil, err
			}
			replayFlagged += flagged
		}
		items, err := listSucceededRelationshipWorkItemsForPartitions(ctx, tx, relationship.query, relationship.domain, affected)
		if err != nil {
			endTargetedReopenBlock(block, err, relationship.domain, 0, 0)
			return nil, err
		}
		toReopen, skippedCount := s.GateReopen(ctx, relationship.domain, items, skipped)
		// Lock-order rule L1: update in work item id order, as the whole
		// pass's wave does, not in listing (updated_at) order. See the
		// function comment.
		toReopen = sortedWorkItemIDs(toReopen)
		n, err := s.reopenWorkItemIDs(ctx, tx, toReopen)
		if err != nil {
			err = fmt.Errorf("reopen %s work items: %w", relationship.domain, err)
			endTargetedReopenBlock(block, err, relationship.domain, 0, skippedCount)
			return nil, err
		}
		transitioned += n
		if s.ClearReopenOwed != nil && len(ungated) > 0 {
			if err := s.ClearReopenOwed(ctx, tx, relationship.domain, ungated); err != nil {
				err = fmt.Errorf("clear %s maintenance reopen owed rows: %w", relationship.domain, err)
				endTargetedReopenBlock(block, err, relationship.domain, 0, skippedCount)
				return nil, err
			}
		}
		reopened[relationship.domain] = len(toReopen)
		endTargetedReopenBlock(block, nil, relationship.domain, len(toReopen), skippedCount)
	}
	for _, domain := range s.CorrelationDomains {
		block := startTargetedReopenBlock(ctx, tracer)
		// The gated domains sit behind the changed-evidence gate (#8283,
		// #10877, #11942 Stage 2B); kubernetes_correlation_materialization is
		// behind its OCI-only epoch gate (#12231).
		var workItemIDs []string
		skippedUnchanged := 0
		switch domain {
		case reducercontract.DomainNameDeployableUnitCorrelation:
			workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
				ctx, tx, domain, affected, s.Queries.DeployableUnit, backfill.ScanDeployableUnitReopenCandidates)
		case reducercontract.DomainNameWorkloadMaterialization:
			workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
				ctx, tx, domain, affected, s.Queries.WorkloadMaterialization, backfill.ScanDeployableUnitReopenCandidates)
		case reducercontract.DomainNameServiceCatalogCorrelation:
			workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
				ctx, tx, domain, affected, s.Queries.ServiceCatalogCorrelation, backfill.ScanDeployableUnitReopenCandidates)
		case reducercontract.DomainNameAWSCloudRuntimeDrift:
			if strings.TrimSpace(s.Queries.AWSCloudRuntimeDrift) != "" {
				workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
					ctx, tx, domain, affected, s.Queries.AWSCloudRuntimeDrift, backfill.ScanAWSDriftReopenCandidates)
			} else {
				workItemIDs, err = listSucceededReducerWorkItemIDsForDomainAndPartitions(ctx, tx, domain, affected, s.Queries.Correlation)
			}
		case reducercontract.DomainNameContainerImageIdentity:
			if strings.TrimSpace(s.Queries.ContainerImageIdentity) != "" {
				workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
					ctx, tx, domain, affected, s.Queries.ContainerImageIdentity, backfill.ScanDeployableUnitReopenCandidates)
			} else {
				workItemIDs, err = listSucceededReducerWorkItemIDsForDomainAndPartitions(ctx, tx, domain, affected, s.Queries.Correlation)
			}
		case reducercontract.DomainNameKubernetesCorrelationMaterialization:
			if strings.TrimSpace(s.Queries.KubernetesCorrelationMaterialization) != "" {
				workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
					ctx, tx, domain, affected, s.Queries.KubernetesCorrelationMaterialization, backfill.ScanDeployableUnitReopenCandidates)
			} else {
				workItemIDs, err = listSucceededReducerWorkItemIDsForDomainAndPartitions(ctx, tx, domain, affected, s.Queries.Correlation)
			}
		case reducercontract.DomainNameKubernetesTopologyMaterialization:
			if strings.TrimSpace(s.Queries.KubernetesTopologyMaterialization) != "" {
				workItemIDs, skippedUnchanged, err = listChangedEvidenceReopenCandidatesForPartitions(
					ctx, tx, domain, affected, s.Queries.KubernetesTopologyMaterialization, backfill.ScanDeployableUnitReopenCandidates)
			} else {
				workItemIDs, err = listSucceededReducerWorkItemIDsForDomainAndPartitions(ctx, tx, domain, affected, s.Queries.Correlation)
			}
		default:
			workItemIDs, err = listSucceededReducerWorkItemIDsForDomainAndPartitions(ctx, tx, domain, affected, s.Queries.Correlation)
		}
		if err != nil {
			endTargetedCorrelationReopenBlock(block, err, domain, 0, 0)
			return nil, err
		}
		// Lock-order rule L1: update in work item id order, matching the whole
		// pass's reopenCorrelationDomain, not in listing (updated_at) order.
		workItemIDs = sortedWorkItemIDs(workItemIDs)
		n, err := s.reopenWorkItemIDs(ctx, tx, workItemIDs)
		if err != nil {
			err = fmt.Errorf("reopen %s work items: %w", domain, err)
			endTargetedCorrelationReopenBlock(block, err, domain, 0, skippedUnchanged)
			return nil, err
		}
		transitioned += n
		reopened[domain] = len(workItemIDs)
		endTargetedCorrelationReopenBlock(block, nil, domain, len(workItemIDs), skippedUnchanged)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit partition-scoped reopen transaction: %w", err)
	}
	committed = true
	// #11615: every targeted reopen runs on deferred maintenance; emit the
	// per-reason counter after the commit so a rolled-back pass never
	// counts. transitioned counts actual transitions, not listings.
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonMaintenanceReopen, transitioned)
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonCrossScopeReplay, replayFlagged)
	return reopened, nil
}

// startTargetedReopenBlock starts the relationship.backfill.reopen block of one
// partition-scoped reopen domain call. It passes nil instruments on purpose:
// the targeted pass runs with instruments off so the whole pass's
// eshu_dp_deferred_backfill_* series keep measuring only the whole pass, and its
// reopen cost is read off the span and log line, tagged pass=targeted.
func startTargetedReopenBlock(ctx context.Context, tracer trace.Tracer) *backfill.BlockSpan {
	return backfill.StartBlock(ctx, tracer, nil, backfill.BlockReopen)
}

// endTargetedReopenBlock ends a block from startTargetedReopenBlock with the
// reopen block's domain, reopened, and skipped_by_memo attributes plus
// pass=targeted, so a targeted reopen is told apart from a whole-pass one.
func endTargetedReopenBlock(block *backfill.BlockSpan, err error, domain string, reopened, skippedByMemo int) {
	block.End(err, append(backfill.ReopenBlockAttrs(domain, reopened, skippedByMemo), backfill.StringAttr("pass", "targeted"))...)
}

// endTargetedCorrelationReopenBlock is endTargetedReopenBlock for a
// correlation domain, which is never memo-gated and carries the
// skipped_unchanged count of the changed-evidence gate (0 for an ungated
// domain).
func endTargetedCorrelationReopenBlock(block *backfill.BlockSpan, err error, domain string, reopened, skippedUnchanged int) {
	block.End(err, append(backfill.ReopenBlockAttrs(domain, reopened, 0),
		backfill.IntAttr("skipped_unchanged", skippedUnchanged), backfill.StringAttr("pass", "targeted"))...)
}

func (s Store) reopenWorkItemIDs(ctx context.Context, tx db.Transaction, workItemIDs []string) (int64, error) {
	if len(workItemIDs) == 0 {
		return 0, nil
	}
	if s.ReopenSucceededBatch != nil {
		return s.ReopenSucceededBatch(ctx, tx, workItemIDs)
	}
	var transitioned int64
	for _, workItemID := range workItemIDs {
		ok, err := s.ReopenSucceeded(ctx, tx, workItemID)
		if err != nil {
			return 0, err
		}
		if ok {
			transitioned++
		}
	}
	return transitioned, nil
}

// sortedWorkItemIDs returns ids sorted by byte order, the order the whole
// pass's planMaintenanceReopenWave sorts its admitted items in (Go string
// comparison), without changing the caller's slice.
func sortedWorkItemIDs(ids []string) []string {
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	return sorted
}

// partitionsOutside returns the distinct partitions of affected that are not
// in skipped, sorted by (scope_id, generation_id). A nil skipped (the memo
// gate failed and every candidate reopens) keeps every partition.
func partitionsOutside(
	affected []backfill.ScopeGenerationPartition,
	skipped map[backfill.ScopeGenerationPartition]struct{},
) []backfill.ScopeGenerationPartition {
	kept := make(map[backfill.ScopeGenerationPartition]struct{}, len(affected))
	for _, partition := range affected {
		if _, skip := skipped[partition]; !skip {
			kept[partition] = struct{}{}
		}
	}
	return sortedPartitions(kept)
}
