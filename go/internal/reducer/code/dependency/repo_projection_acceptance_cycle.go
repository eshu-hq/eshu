// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func (r *RepoDependencyProjectionRunner) processAcceptanceUnit(
	ctx context.Context,
	now time.Time,
	acceptanceUnitID string,
	reader RepoDependencyProjectionIntentReader,
	result worker.PartitionProcessResult,
	cycleStart time.Time,
	alreadyReportedTorn map[string]struct{},
) (worker.PartitionProcessResult, []sharedintent.Row, int, error) {
	return r.processAcceptanceUnitWithCache(
		ctx, now, acceptanceUnitID, reader, result, cycleStart, alreadyReportedTorn, r.newCycleProbeCache(),
	)
}

func (r *RepoDependencyProjectionRunner) processAcceptanceUnitWithCache(
	ctx context.Context,
	now time.Time,
	acceptanceUnitID string,
	reader RepoDependencyProjectionIntentReader,
	result worker.PartitionProcessResult,
	cycleStart time.Time,
	alreadyReportedTorn map[string]struct{},
	probeCache *repoDependencyCycleProbeCache,
) (worker.PartitionProcessResult, []sharedintent.Row, int, error) {
	loadAllStart := time.Now()
	rows, err := r.loadAllAcceptanceUnitIntents(ctx, reader, acceptanceUnitID)
	result.LoadAllDurationSeconds = time.Since(loadAllStart).Seconds()
	if err != nil {
		result.LeaseAcquired = true
		return result, nil, 0, err
	}
	result.AcceptanceUnitRows = len(rows)
	if err := validateRepoDependencySourceRepositoryIdentity(acceptanceUnitID, rows); err != nil {
		result.LeaseAcquired = true
		return result, nil, 0, err
	}

	lookup := r.AcceptedGen
	if r.AcceptedGenPrefetch != nil {
		prefetchStart := time.Now()
		resolvedLookup, err := r.AcceptedGenPrefetch(ctx, rows)
		result.AcceptancePrefetchDurationSeconds = time.Since(prefetchStart).Seconds()
		if err != nil {
			result.LeaseAcquired = true
			return result, nil, 0, fmt.Errorf("prefetch accepted generations: %w", err)
		}
		lookup = resolvedLookup
	}

	active, staleIDs := worker.FilterAuthoritativeIntents(rows, lookup)

	unitAbsentDrained, unitAbsentTorn, err := r.drainUnitAbsentAcceptance(ctx, now, reader, rows, active, staleIDs, alreadyReportedTorn)
	if err != nil {
		result.LeaseAcquired = true
		return result, nil, 0, err
	}

	// Drain rows covered by a newer emitted full generation (#7165): the
	// successor re-emits their edges, so replaying them would be a wasted
	// retract/write cycle. Drained rows join the stale set and are marked
	// completed without a write; a pure-drain cycle still runs the forced
	// retract below (#7736 F5). A lookup error fails the cycle instead of
	// guessing.
	kept, drainable, err := worker.SplitCoveredByFullSuccessorRows(ctx, reader, reducercontract.DomainRepoDependency, active)
	if err != nil {
		result.LeaseAcquired = true
		return result, nil, 0, fmt.Errorf("split generations covered by emitted full successor: %w", err)
	}
	for _, row := range drainable {
		staleIDs = append(staleIDs, row.IntentID)
	}
	active = kept
	worker.AcceptanceTelemetry{Instruments: r.Instruments, Logger: r.Logger}.RecordCoveredByFullSuccessorIntents(
		ctx, "repo_dependency_projection", reducercontract.DomainRepoDependency, len(drainable),
	)
	result.StaleIntents = len(staleIDs)
	result.ActiveIntents = len(active)
	result.CoveredByFullSuccessorIntents = len(drainable)
	// The result already carries the selection drain's counts (#7853); the
	// selected unit's own drain adds to them.
	result.AbsentGenerationGoneIntents += unitAbsentDrained
	result.AbsentAcceptanceTornWrites += unitAbsentTorn
	if len(active) == 0 && len(staleIDs) == 0 && unitAbsentDrained == 0 {
		result.LeaseAcquired = true
		return result, active, 0, nil
	}

	result.LeaseAcquired = true
	writtenGroups := 0
	if len(active) > 0 {
		var deferred bool
		result, writtenGroups, deferred, err = r.projectActiveAcceptanceRows(
			ctx, now, acceptanceUnitID, rows, active, staleIDs, result, cycleStart, probeCache,
		)
		if err != nil {
			return result, active, writtenGroups, err
		}
		if deferred {
			return result, nil, writtenGroups, nil
		}
	}
	// #7736 F5 drain-forced-retract marker: a pure-drain cycle (nothing
	// kept, drainable rows present) runs retract on the drained scope before
	// marking completed, with no write and no skip check. This lane is
	// otherwise upsert-only (repoDependencyNeedsRetract has no history arm),
	// so without the forced retract a crash-window partial write (write ok,
	// mark failed) ahead of the drain would linger: the drained rows
	// complete without a write, and the successor's cycle has neither stale
	// IDs nor delete actions to force its own retract. The drain only fires
	// for the accepted generation, which the successor has not yet
	// superseded, so this retract cannot wipe the successor's edges: the
	// drain always precedes the successor's write. All-stale cycles with no
	// drainable rows keep the old skip.
	if len(active) == 0 && len(drainable) > 0 {
		retractStart := time.Now()
		retractedRows, err := r.retractRepo(ctx, drainable)
		result.RetractDurationSeconds = time.Since(retractStart).Seconds()
		if err != nil {
			return result, active, writtenGroups, err
		}
		result.RetractedRows = retractedRows
	}

	processedIDs := make([]string, 0, len(staleIDs)+len(active))
	processedIDs = append(processedIDs, staleIDs...)
	for _, row := range active {
		processedIDs = append(processedIDs, row.IntentID)
	}
	if len(processedIDs) > 0 {
		markCompletedStart := time.Now()
		affected, err := reader.MarkIntentsCompleted(ctx, processedIDs, now)
		if err != nil {
			return result, active, writtenGroups, fmt.Errorf("mark repo dependency intents completed: %w", err)
		}
		result.MarkCompletedDurationSeconds = time.Since(markCompletedStart).Seconds()
		// A short mark is a WARN, not an error: the missing rows were
		// deleted or completed concurrently (#7853).
		if affected < int64(len(processedIDs)) && r.Logger != nil {
			r.Logger.WarnContext(
				ctx,
				"repo dependency projection marked fewer intents completed than requested; rows were deleted or completed concurrently",
				slog.String("runner", "repo_dependency_projection"),
				log.Domain(reducercontract.DomainRepoDependency),
				slog.Int("requested_intents", len(processedIDs)),
				slog.Int64("completed_intents", affected),
				telemetry.PhaseAttr(telemetry.PhaseShared),
			)
		}
	}
	r.clearDeadLetterDeferred(acceptanceUnitID)
	result.ProcessedIntents = len(processedIDs)
	result.ProcessingDurationSeconds = time.Since(cycleStart).Seconds()
	return result, active, writtenGroups, nil
}

// drainUnitAbsentAcceptance drains the selected unit's absent-acceptance rows
// whose scope generation is gone (#7853): the acceptance row can vanish
// between selection and this load. It drains the generation-gone subset
// inline and keeps torn writes pending. The metric is recorded in the drain,
// exactly once. Torn rows the selection already reported ride
// alreadyReportedTorn so each row WARNs and counts once per cycle (#8509).
//
// Drained unit rows stay OUT of the caller's stale set: they are already
// marked completed inside the drain, and joining staleIDs would mark them
// twice and double-count them as processed. They count under the
// absent-generation-gone reason recorded in the drain. Torn rows stay pending
// and were WARNed in the drain.
func (r *RepoDependencyProjectionRunner) drainUnitAbsentAcceptance(
	ctx context.Context,
	now time.Time,
	reader RepoDependencyProjectionIntentReader,
	rows []sharedintent.Row,
	active []sharedintent.Row,
	staleIDs []string,
	alreadyReportedTorn map[string]struct{},
) (drainedCount, tornCount int, err error) {
	acceptanceTelemetry := worker.AcceptanceTelemetry{Instruments: r.Instruments, Logger: r.Logger}
	unitAbsent := make(map[string]sharedintent.Row, len(rows))
	for _, row := range worker.AbsentAcceptanceRows(rows, active, staleIDs) {
		unitAbsent[row.IntentID] = row
	}
	unitDrained, unitKeptIDs, err := worker.DrainAbsentAcceptance(
		ctx, now, acceptanceTelemetry,
		"repo_dependency_projection", reducercontract.DomainRepoDependency, reader, unitAbsent, alreadyReportedTorn,
	)
	if err != nil {
		return 0, 0, fmt.Errorf("drain absent acceptance rows: %w", err)
	}
	return len(unitDrained), len(unitKeptIDs), nil
}

func validateRepoDependencySourceRepositoryIdentity(
	acceptanceUnitID string,
	rows []sharedintent.Row,
) error {
	expectedRepoID := strings.TrimSpace(acceptanceUnitID)
	if expectedRepoID == "" {
		return fmt.Errorf("repo dependency source repository identity is missing gated acceptance unit")
	}
	for _, row := range rows {
		rowAcceptanceUnitID := strings.TrimSpace(row.AcceptanceUnitID)
		repositoryID := strings.TrimSpace(row.RepositoryID)
		payloadRepoID := repoDependencyPayloadString(row, "repo_id")
		if rowAcceptanceUnitID == expectedRepoID &&
			repositoryID == expectedRepoID &&
			payloadRepoID == expectedRepoID {
			continue
		}
		return fmt.Errorf(
			"repo dependency intent %q source repository identity mismatch: gated acceptance_unit_id=%q, acceptance_unit_id=%q, repository_id=%q, payload.repo_id=%q",
			row.IntentID,
			expectedRepoID,
			rowAcceptanceUnitID,
			repositoryID,
			payloadRepoID,
		)
	}
	return nil
}

// replayWorkloadMaterializationFenceRequest sends one fenced replay request
// and reports the closed outcome. A replayer that does not implement
// [WorkloadMaterializationFenceOutcomeReplayer] reports only a boolean, so
// its unscheduled answer stays [WorkloadMaterializationReplayNotScheduled]
// and the caller fails closed on it.
func replayWorkloadMaterializationFenceRequest(
	ctx context.Context,
	replayer WorkloadMaterializationFenceReplayer,
	request workloadMaterializationFenceRequest,
) (WorkloadMaterializationReplayOutcome, error) {
	if replayer, ok := replayer.(WorkloadMaterializationFenceOutcomeReplayer); ok {
		return replayer.ReplayWorkloadMaterializationForFenceOutcome(
			ctx, request.scopeID, request.generationID, request.entityKey, request.repoID, request.fence,
		)
	}
	replayed, err := replayer.ReplayWorkloadMaterializationForFence(
		ctx, request.scopeID, request.generationID, request.entityKey, request.repoID, request.fence,
	)
	if err != nil {
		return WorkloadMaterializationReplayNotScheduled, err
	}
	if replayed {
		return WorkloadMaterializationReplayScheduled, nil
	}
	return WorkloadMaterializationReplayNotScheduled, nil
}

// skipFencedReplayIfRetired re-checks freshness without the cache: a
// supersede that landed after the first check retires the request, so it is
// skipped. On the active generation the replay is owed and cannot run: it is
// counted under reason and the caller fails closed. It reports whether the
// request was skipped.
func (r *RepoDependencyProjectionRunner) skipFencedReplayIfRetired(
	ctx context.Context,
	freshness *repoDependencyGenerationFreshness,
	request workloadMaterializationFenceRequest,
	reason string,
) (bool, error) {
	retiredNow, err := freshness.retiredNow(ctx, request.scopeID, request.generationID)
	if err != nil {
		return false, err
	}
	if retiredNow {
		if freshness.firstSkip(request.workloadMaterializationReplayRequest) {
			r.recordRepoDependencyReplaySkipped(ctx, request.workloadMaterializationReplayRequest, true)
		}
		return true, nil
	}
	r.recordRepoDependencyGenerationAnomaly(
		ctx, request.scopeID, request.generationID, request.entityKey,
		reason, 1,
	)
	return false, nil
}

func errRepoDependencyFencedReplayNotScheduled(request workloadMaterializationFenceRequest) error {
	return fmt.Errorf(
		"workload materialization fenced replay was not scheduled for scope %q generation %q entity %q",
		request.scopeID,
		request.generationID,
		request.entityKey,
	)
}

// dropRetiredFenceRequests removes the fenced replay requests whose generation
// is no longer the scope's active generation, counting each as skipped.
func (r *RepoDependencyProjectionRunner) dropRetiredFenceRequests(
	ctx context.Context,
	requests []workloadMaterializationFenceRequest,
	freshness *repoDependencyGenerationFreshness,
) ([]workloadMaterializationFenceRequest, error) {
	kept := make([]workloadMaterializationFenceRequest, 0, len(requests))
	for _, request := range requests {
		retired, err := freshness.retired(ctx, request.scopeID, request.generationID)
		if err != nil {
			return nil, err
		}
		if retired {
			if freshness.firstSkip(request.workloadMaterializationReplayRequest) {
				r.recordRepoDependencyReplaySkipped(ctx, request.workloadMaterializationReplayRequest, true)
			}
			continue
		}
		kept = append(kept, request)
	}
	return kept, nil
}

// recordInactiveAcceptedGenerationRows counts the active rows about to be
// written whose accepted generation is no longer the scope's active
// generation, and logs one WARN per scope generation for the cycle. It changes
// no behavior: the rows still project. A freshness lookup error is left to the
// replay path, which fails the cycle closed, so it is not reported here.
func (r *RepoDependencyProjectionRunner) recordInactiveAcceptedGenerationRows(
	ctx context.Context,
	rows []sharedintent.Row,
	freshness *repoDependencyGenerationFreshness,
) {
	type scopeGeneration struct{ scopeID, generationID string }
	counts := make(map[scopeGeneration]int, len(rows))
	order := make([]scopeGeneration, 0, len(rows))
	for _, row := range rows {
		key := scopeGeneration{
			scopeID:      strings.TrimSpace(row.ScopeID),
			generationID: strings.TrimSpace(row.GenerationID),
		}
		if key.scopeID == "" || key.generationID == "" {
			continue
		}
		if _, seen := counts[key]; !seen {
			order = append(order, key)
		}
		counts[key]++
	}
	for _, key := range order {
		retired, err := freshness.retired(ctx, key.scopeID, key.generationID)
		if err != nil || !retired {
			continue
		}
		r.recordRepoDependencyGenerationAnomaly(
			ctx, key.scopeID, key.generationID, "",
			telemetry.RepoDependencyAnomalyInactiveAcceptedGeneration, counts[key],
		)
	}
}

// replayWorkloadMaterializationAfterWrite sends the post-write workload
// replay for one acceptance unit's written rows. It fences every active row's
// input set (not just RUNS_ON), so a no-change cycle compares equal against
// the stored fence and leaves the succeeded verdict alone, while a pure
// non-RUNS_ON change still re-materializes workload instead of stranding a
// stale verdict (#10972). Retired generations are dropped before any replay,
// active-generation dead-lettered items defer only this unit (#11874), and
// any other unscheduled active replay fails the cycle closed.
func (r *RepoDependencyProjectionRunner) replayWorkloadMaterializationAfterWrite(
	ctx context.Context,
	active []sharedintent.Row,
	freshness *repoDependencyGenerationFreshness,
) (int, time.Duration, *workloadMaterializationReplayRequest, error) {
	replayStart := time.Now()
	fenceRequests, err := repoDependencyFenceRequests(active)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("replay workload materialization after repo dependency projection: %w", err)
	}
	fenceRequests, err = r.dropRetiredFenceRequests(ctx, fenceRequests, freshness)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("replay workload materialization after repo dependency projection: %w", err)
	}
	replayRequests, deferredReq, err := r.replayWorkloadMaterializationForFence(ctx, fenceRequests, freshness)
	if err != nil {
		return replayRequests, time.Since(replayStart), nil, fmt.Errorf("replay workload materialization after repo dependency projection: %w", err)
	}
	return replayRequests, time.Since(replayStart), deferredReq, nil
}

func (r *RepoDependencyProjectionRunner) replayWorkloadMaterializationForFence(
	ctx context.Context,
	requests []workloadMaterializationFenceRequest,
	freshness *repoDependencyGenerationFreshness,
) (int, *workloadMaterializationReplayRequest, error) {
	replayer, ok := r.WorkloadMaterializationReplayer.(WorkloadMaterializationFenceReplayer)
	if !ok {
		return 0, nil, fmt.Errorf("repo dependency RUNS_ON workload replayer does not support readiness fences")
	}
	for i, request := range requests {
		outcome, err := replayWorkloadMaterializationFenceRequest(ctx, replayer, request)
		if err != nil {
			return i + 1, nil, err
		}
		switch outcome {
		case WorkloadMaterializationReplayScheduled:
		case WorkloadMaterializationReplayDeadLettered:
			// A dead-lettered stable item on a retired generation has nothing
			// left to replay (#7670). On an active generation defer only this
			// acceptance unit without quarantining the partition lease (#11874).
			retiredNow, err := freshness.retiredNow(ctx, request.scopeID, request.generationID)
			if err != nil {
				return i + 1, nil, err
			}
			if retiredNow {
				if freshness.firstSkip(request.workloadMaterializationReplayRequest) {
					r.recordRepoDependencyReplaySkipped(ctx, request.workloadMaterializationReplayRequest, true)
				}
				continue
			}
			deferred := request.workloadMaterializationReplayRequest
			return i + 1, &deferred, nil
		case WorkloadMaterializationReplaySuperseded:
			// A superseded stable item is nothing to replay only when the
			// generation is retired. Re-check, because a supersede can land
			// between the first check and this replay. On the active
			// generation the queue never revives the item, so the owed
			// materialization cannot run: count it on the shared anomaly and
			// fail closed.
			skipped, err := r.skipFencedReplayIfRetired(ctx, freshness, request, telemetry.RepoDependencyAnomalySupersededItemOnActiveGeneration)
			if err != nil {
				return i + 1, nil, err
			}
			if skipped {
				continue
			}
			return i + 1, nil, errRepoDependencyFencedReplayNotScheduled(request)
		default:
			// Any other unscheduled replay keeps failing: re-check, skip
			// when retired, else count it under the fenced reason and fail
			// closed.
			skipped, err := r.skipFencedReplayIfRetired(ctx, freshness, request, telemetry.RepoDependencyAnomalyUnscheduledFencedReplayOnActiveGeneration)
			if err != nil {
				return i + 1, nil, err
			}
			if skipped {
				continue
			}
			return i + 1, nil, errRepoDependencyFencedReplayNotScheduled(request)
		}
	}
	return len(requests), nil, nil
}
