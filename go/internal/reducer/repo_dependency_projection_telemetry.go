// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func (r *RepoDependencyProjectionRunner) recordRepoDependencyCycle(
	ctx context.Context,
	acceptanceUnitID string,
	rows []sharedintent.Row,
	writtenRows int,
	writtenGroups int,
	startedAt time.Time,
	timing worker.PartitionProcessResult,
) {
	duration := time.Since(startedAt).Seconds()
	if r.Instruments != nil {
		attrs := metric.WithAttributes(telemetry.AttrDomain(reducercontract.DomainRepoDependency))
		r.Instruments.CanonicalWriteDuration.Record(ctx, duration, attrs)
		r.Instruments.CanonicalWrites.Add(ctx, int64(writtenRows), attrs)
		recordRepoDependencyStepDurations(ctx, r.Instruments, timing)
	}
	if r.Logger != nil {
		r.Logger.InfoContext(
			ctx,
			"repo dependency projection cycle completed",
			slog.String(telemetry.LogKeyAcceptanceUnitID, acceptanceUnitID),
			slog.Int("written_rows", writtenRows),
			slog.Int("written_groups", writtenGroups),
			slog.Int("processed_intents", timing.ProcessedIntents),
			slog.Int("active_intents", timing.ActiveIntents),
			slog.Int("stale_intents", timing.StaleIntents),
			slog.Int("absent_generation_gone_intents", timing.AbsentGenerationGoneIntents),
			slog.Int("absent_acceptance_torn_writes", timing.AbsentAcceptanceTornWrites),
			slog.Int("acceptance_unit_rows", timing.AcceptanceUnitRows),
			slog.Int("replay_requests", timing.ReplayRequests),
			slog.Int("active_generations", len(uniqueGenerationIDs(rows))),
			slog.Float64("duration_seconds", duration),
			slog.Float64("processing_duration_seconds", timing.ProcessingDurationSeconds),
			slog.Float64("selection_duration_seconds", timing.SelectionDurationSeconds),
			slog.Float64("load_all_duration_seconds", timing.LoadAllDurationSeconds),
			slog.Float64("acceptance_prefetch_duration_seconds", timing.AcceptancePrefetchDurationSeconds),
			slog.Float64("retract_duration_seconds", timing.RetractDurationSeconds),
			slog.Float64("write_duration_seconds", timing.WriteDurationSeconds),
			slog.Float64("replay_duration_seconds", timing.ReplayDurationSeconds),
			slog.Float64("mark_completed_duration_seconds", timing.MarkCompletedDurationSeconds),
			slog.Float64("lease_claim_duration_seconds", timing.LeaseClaimDurationSeconds),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

// startLeaseHeartbeat renews the source-repo lane lease while graph writes are
// in flight so slow backend calls cannot make active work appear abandoned.
func (r *RepoDependencyProjectionRunner) startLeaseHeartbeat(ctx context.Context) (context.Context, func() error) {
	interval := repoDependencyLeaseHeartbeatInterval(r.Config.leaseTTL())
	if interval <= 0 {
		return ctx, func() error { return nil }
	}
	heartbeatCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stopped := make(chan struct{})
	var failureMu sync.Mutex
	var failure error
	var once sync.Once
	recordFailure := func(err error) {
		failureMu.Lock()
		if failure != nil {
			failureMu.Unlock()
			return
		}
		failure = fmt.Errorf("repo dependency lease heartbeat failed: %w", err)
		failureMu.Unlock()
		if r.Logger != nil {
			r.Logger.WarnContext(
				heartbeatCtx,
				"repo dependency lease heartbeat failed",
				log.Domain(reducercontract.DomainRepoDependency),
				telemetry.PhaseAttr(telemetry.PhaseReduction),
				log.Err(err),
			)
		}
		cancel()
	}
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatCtx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				claimed, err := r.LeaseManager.ClaimPartitionLease(
					heartbeatCtx,
					reducercontract.DomainRepoDependency,
					r.Config.partitionID(),
					r.Config.partitionCount(),
					r.Config.leaseOwner(),
					r.Config.leaseTTL(),
				)
				if err != nil {
					if errors.Is(err, context.Canceled) {
						return
					}
					recordFailure(err)
					return
				}
				if !claimed {
					recordFailure(errors.New("repo dependency lease heartbeat lost ownership"))
					return
				}
			}
		}
	}()
	var stopErr error
	return heartbeatCtx, func() error {
		once.Do(func() {
			close(done)
			cancel()
			<-stopped
			failureMu.Lock()
			stopErr = failure
			failureMu.Unlock()
		})
		return stopErr
	}
}

func repoDependencyLeaseHeartbeatInterval(leaseTTL time.Duration) time.Duration {
	if leaseTTL <= 0 {
		return 0
	}
	interval := leaseTTL / 3
	if interval <= 0 {
		return leaseTTL
	}
	if interval > time.Minute {
		return time.Minute
	}
	return interval
}

// recordRepoDependencyQuiescenceBlocked leaves operator-visible evidence for
// a cycle held shut by the canonical-code quiescence gate (#6184), mirroring
// the code-call lane's recordCodeCallTiming on its blocked path. It records
// the same per-cycle instruments as a completed cycle -- so a lane held shut
// for hours shows a steady series instead of a gap that reads as a dead
// lane -- with a distinct log line naming the gate, since no write ran.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyQuiescenceBlocked(
	ctx context.Context,
	startedAt time.Time,
) {
	duration := time.Since(startedAt).Seconds()
	if r.Instruments != nil {
		attrs := metric.WithAttributes(telemetry.AttrDomain(reducercontract.DomainRepoDependency))
		r.Instruments.CanonicalWriteDuration.Record(ctx, duration, attrs)
		r.Instruments.CanonicalWrites.Add(ctx, 0, attrs)
		if r.Instruments.SharedProjectionLaneBlocked != nil {
			// #7133: the lane-blocked counter both gated lanes share.
			r.Instruments.SharedProjectionLaneBlocked.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainRepoDependency),
				telemetry.AttrReason(projection.BlockedReasonCanonicalCodeQuiescence),
			))
		}
	}
	if r.Logger != nil {
		r.Logger.InfoContext(
			ctx,
			"repo dependency projection cycle blocked on canonical-code quiescence",
			slog.Int("blocked_readiness", 1),
			slog.Float64("duration_seconds", duration),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

// recordRepoDependencyLeaseContended logs the first refused claim of a
// contention episode: another owner (a sibling replica, or a lease a dead
// process left behind) holds this partition, so the lane makes no progress
// until that lease expires or is released. Before #6747 a refused claim
// returned an empty cycle with no signal at all, and a stalled
// repo_dependency drain could not be attributed from the runner's own log.
// One line per episode keeps a long hold readable; the acquired line below
// closes the episode.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyLeaseContended(ctx context.Context) {
	if r.leaseContended {
		return
	}
	r.leaseContended = true
	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"repo dependency partition lease held by another owner",
		slog.Int("partition_id", r.Config.partitionID()),
		slog.Int("partition_count", r.Config.partitionCount()),
		slog.String("lease_owner", r.Config.leaseOwner()),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

// recordRepoDependencyLeaseAcquired closes a contention episode opened by
// recordRepoDependencyLeaseContended. A claim that succeeds without a prior
// refusal logs nothing.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyLeaseAcquired(ctx context.Context) {
	if !r.leaseContended {
		return
	}
	r.leaseContended = false
	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"repo dependency partition lease acquired after contention",
		slog.Int("partition_id", r.Config.partitionID()),
		slog.Int("partition_count", r.Config.partitionCount()),
		slog.String("lease_owner", r.Config.leaseOwner()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

func (r *RepoDependencyProjectionRunner) recordRepoDependencyWorkloadReadinessBlocked(
	ctx context.Context,
	acceptanceUnitID string,
	startedAt time.Time,
) {
	duration := time.Since(startedAt).Seconds()
	if r.Instruments != nil {
		attrs := metric.WithAttributes(telemetry.AttrDomain(reducercontract.DomainRepoDependency))
		r.Instruments.CanonicalWriteDuration.Record(ctx, duration, attrs)
		r.Instruments.CanonicalWrites.Add(ctx, 0, attrs)
	}
	if r.Logger != nil {
		r.Logger.InfoContext(
			ctx,
			"repo dependency RUNS_ON blocked on workload-materialization readiness",
			slog.String("acceptance_unit_id", acceptanceUnitID),
			slog.Int("blocked_readiness", 1),
			slog.Float64("duration_seconds", duration),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

func recordRepoDependencyStepDurations(
	ctx context.Context,
	instruments *telemetry.Instruments,
	timing worker.PartitionProcessResult,
) {
	steps := []struct {
		phase    string
		duration float64
	}{
		{phase: "selection", duration: timing.SelectionDurationSeconds},
		{phase: "load_all", duration: timing.LoadAllDurationSeconds},
		{phase: "acceptance_prefetch", duration: timing.AcceptancePrefetchDurationSeconds},
		{phase: "retract", duration: timing.RetractDurationSeconds},
		{phase: "write", duration: timing.WriteDurationSeconds},
		{phase: "replay", duration: timing.ReplayDurationSeconds},
		{phase: "mark_completed", duration: timing.MarkCompletedDurationSeconds},
	}
	for _, step := range steps {
		if step.duration <= 0 {
			continue
		}
		instruments.SharedProjectionStepDuration.Record(
			ctx,
			step.duration,
			metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainRepoDependency),
				telemetry.AttrWritePhase(step.phase),
				telemetry.AttrOutcome("completed"),
			),
		)
	}
}

func (r *RepoDependencyProjectionRunner) recordRepoDependencyCycleFailure(ctx context.Context, err error, duration float64) {
	failureClass := "repo_dependency_projection_cycle_error"
	var quarantineErr *repoDependencyLeaseQuarantineError
	leaseQuarantined := errors.As(err, &quarantineErr)
	quarantineReason := repoDependencyLeaseQuarantineReason(err)
	if leaseQuarantined {
		failureClass = "repo_dependency_projection_lease_quarantined"
		if r.Instruments != nil {
			r.Instruments.SharedProjectionLeaseQuarantines.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainRepoDependency),
				attribute.String("reason", quarantineReason),
			))
		}
	} else if IsRetryable(err) {
		failureClass = "repo_dependency_projection_retryable"
	}
	if r.Logger == nil {
		return
	}
	logAttrs := make([]any, 0, 8)
	for _, attr := range telemetry.DomainAttrs(string(reducercontract.DomainRepoDependency), "") {
		logAttrs = append(logAttrs, attr)
	}
	logAttrs = append(
		logAttrs,
		slog.Float64("duration_seconds", duration),
		slog.Bool("retryable", IsRetryable(err)),
		log.Err(err),
		telemetry.FailureClassAttr(failureClass),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
	if leaseQuarantined {
		logAttrs = append(
			logAttrs,
			slog.Bool("lease_quarantined", true),
			slog.String("quarantine_reason", quarantineReason),
			slog.Float64("quarantine_duration_seconds", quarantineErr.delay.Seconds()),
		)
	}
	r.Logger.ErrorContext(ctx, "repo dependency projection cycle failed", logAttrs...)
}

func (r *RepoDependencyProjectionRunner) validate() error {
	if r.IntentReader == nil {
		return errors.New("repo dependency projection runner: intent reader is required")
	}
	if r.LeaseManager == nil {
		return errors.New("repo dependency projection runner: lease manager is required")
	}
	if r.EdgeWriter == nil {
		return errors.New("repo dependency projection runner: edge writer is required")
	}
	if r.AcceptedGen == nil {
		return errors.New("repo dependency projection runner: accepted generation lookup is required")
	}
	if r.AcceptanceUnitGate == nil {
		return errors.New("repo dependency projection runner: acceptance unit gate is required")
	}
	if r.WorkloadMaterializationReplayer == nil {
		return errors.New("repo dependency projection runner: workload materialization replayer is required")
	}
	if _, ok := r.WorkloadMaterializationReplayer.(WorkloadMaterializationFenceReplayer); !ok {
		return errors.New("repo dependency projection runner: workload materialization replayer must support readiness fences")
	}
	if r.WorkloadReadinessPrefetch == nil {
		return errors.New("repo dependency projection runner: workload readiness prefetch is required")
	}
	if r.Config.leaseTTL() <= r.Config.requiredLeaseSafetyBudget() {
		return fmt.Errorf(
			"repo dependency projection runner: lease TTL %s must exceed safety budget %s",
			r.Config.leaseTTL(),
			r.Config.requiredLeaseSafetyBudget(),
		)
	}
	return nil
}

func (r *RepoDependencyProjectionRunner) wait(ctx context.Context, interval time.Duration) error {
	if r.Wait != nil {
		return r.Wait(ctx, interval)
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func repoDependencyPollBackoff(base time.Duration, consecutiveEmpty int) time.Duration {
	backoff := base
	for i := 1; i < consecutiveEmpty && i < 4; i++ {
		backoff *= 2
	}
	if backoff > maxRepoDependencyPollInterval {
		backoff = maxRepoDependencyPollInterval
	}
	return backoff
}

// recordRepoDependencyReplaySkipped counts and logs one replay request skipped
// because its generation is no longer the scope's active generation. fenced
// marks a RUNS_ON readiness replay. The increment is independent of the cycle
// context so a cancelled cycle still records the skip.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyReplaySkipped(
	ctx context.Context,
	request workloadMaterializationReplayRequest,
	fenced bool,
) {
	if r.Instruments != nil && r.Instruments.RepoDependencyReplaySkipped != nil {
		r.Instruments.RepoDependencyReplaySkipped.Add(
			context.WithoutCancel(ctx), 1,
			metric.WithAttributes(telemetry.AttrReason(telemetry.RepoDependencyReplaySkipInactiveGeneration)),
		)
	}
	if r.Logger != nil {
		r.Logger.WarnContext(
			ctx, "repo dependency workload materialization replay skipped: nothing to replay",
			log.ScopeID(request.scopeID),
			log.GenerationID(request.generationID),
			log.Domain(reducercontract.DomainRepoDependency),
			slog.String("entity_key", request.entityKey),
			slog.Bool("fenced", fenced),
			slog.String(telemetry.MetricDimensionReason, telemetry.RepoDependencyReplaySkipInactiveGeneration),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

// recordRepoDependencyGenerationAnomaly counts rows and logs one generation
// state an operator should see: reason is one of the closed
// telemetry.RepoDependencyAnomaly* values. entityKey is empty when the state is
// per generation rather than per replay request.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyGenerationAnomaly(
	ctx context.Context,
	scopeID, generationID, entityKey, reason string,
	rows int,
) {
	if r.Instruments != nil && r.Instruments.RepoDependencyGenerationAnomalies != nil {
		r.Instruments.RepoDependencyGenerationAnomalies.Add(
			context.WithoutCancel(ctx), int64(rows),
			metric.WithAttributes(telemetry.AttrReason(reason)),
		)
	}
	if r.Logger != nil {
		r.Logger.WarnContext(
			ctx, "repo dependency generation anomaly",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			log.Domain(reducercontract.DomainRepoDependency),
			slog.String("entity_key", entityKey),
			slog.Int("rows", rows),
			slog.String(telemetry.MetricDimensionReason, reason),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

// recordRepoDependencyDeadLetterDeferred counts and logs one active-generation
// acceptance unit deferred because its target workload-materialization work
// item is in status = 'dead_letter' (#11874). Only that unit is deferred and
// the partition lease is released cleanly without quarantine.
func (r *RepoDependencyProjectionRunner) recordRepoDependencyDeadLetterDeferred(
	ctx context.Context,
	acceptanceUnitID string,
	request workloadMaterializationReplayRequest,
) {
	if r.Instruments != nil && r.Instruments.RepoDependencyGenerationAnomalies != nil {
		r.Instruments.RepoDependencyGenerationAnomalies.Add(
			context.WithoutCancel(ctx), 1,
			metric.WithAttributes(telemetry.AttrReason(telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration)),
		)
	}
	if r.Logger != nil {
		r.Logger.WarnContext(
			ctx, "repo dependency acceptance unit deferred: active-generation workload materialization is dead-lettered",
			slog.String(telemetry.LogKeyAcceptanceUnitID, acceptanceUnitID),
			log.ScopeID(request.scopeID),
			log.GenerationID(request.generationID),
			log.Domain(reducercontract.DomainRepoDependency),
			slog.String("entity_key", request.entityKey),
			slog.String(telemetry.MetricDimensionReason, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}
