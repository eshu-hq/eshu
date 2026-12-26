// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// drainProjector runs projection workers concurrently. Each worker claims
// work items from the queue, loads facts, projects, and acks independently.
//
// Concurrency model:
//   - N goroutine workers compete for work via workSource.Claim (Postgres
//     SELECT ... FOR UPDATE SKIP LOCKED ensures exactly-once delivery).
//   - A per-item projection failure is routed to the queue Fail path
//     (retry/dead-letter) and isolated: the worker continues and sibling
//     workers are NOT canceled (#4464 — a single slow/timed-out canonical write
//     must not abort the whole run). A transient claim conflict
//     (failure.ErrWorkClaimConflict) is retried by claimProjectorWork and does
//     not cancel siblings either (#7122). Only a fatal error cancels the shared
//     context, and those are joined: a non-conflict Claim failure, a claim
//     conflict that persists past maxConsecutiveClaimConflicts, or a Fail-path
//     write failure.
//   - An atomic counter tracks completed items for structured log output.
//
// Tuning: set ESHU_PROJECTION_WORKERS to control parallelism. Default is
// min(NumCPU, 8). Monitor eshu_dp_projector_run_duration_seconds and
// eshu_dp_queue_claim_duration_seconds{queue=projector} to identify whether
// the bottleneck is CPU (increase workers) or I/O (tune Postgres connections).
func drainProjector(
	ctx context.Context,
	workSource projector.ProjectorWorkSource,
	factStore projector.FactStore,
	runner projector.ProjectionRunner,
	workSink projector.ProjectorWorkSink,
	baselineFence projector.DeltaBaselineFence,
	writeMarker projector.ProjectionWriteMarker,
	heartbeater projector.ProjectorWorkHeartbeater,
	heartbeatInterval time.Duration,
	workers int,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	if baselineFence == nil { // #7319: never project unfenced.
		return errors.New("bootstrap projector: delta baseline fence is required")
	}
	if writeMarker == nil { // #7389: never write the graph unrecorded.
		return errors.New("bootstrap projector: projection write marker is required")
	}
	if workers <= 1 {
		return drainProjectorSequential(ctx, workSource, factStore, runner, workSink, baselineFence, writeMarker, heartbeater, heartbeatInterval, tracer, instruments, logger)
	}

	overallStart := time.Now()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu        sync.Mutex
		errs      []error
		wg        sync.WaitGroup
		completed atomic.Int64
		failed    atomic.Int64
	)

	for i := 0; i < workers; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}

				if err := drainProjectorWorkItem(
					ctx, workSource, factStore, runner, workSink, baselineFence, writeMarker,
					heartbeater, heartbeatInterval,
					workerID, &completed, tracer, instruments, logger,
				); err != nil {
					if errors.Is(err, errProjectorDrained) {
						return
					}
					if errors.Is(err, errProjectorItemFailed) {
						failed.Add(1)
						continue
					}
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					cancel()
					return
				}
			}
		}()
	}

	wg.Wait()

	totalCompleted := completed.Load()
	totalFailed := failed.Load()
	if logger != nil {
		logger.InfoContext(
			ctx, "bootstrap projection complete",
			slog.Int64("items_projected", totalCompleted),
			slog.Int64("items_failed", totalFailed),
			slog.Int("workers", workers),
			slog.Float64("total_duration_seconds", time.Since(overallStart).Seconds()),
			telemetry.PhaseAttr(telemetry.PhaseProjection),
		)
	}
	if joined := errors.Join(errs...); joined != nil {
		return joined
	}
	if totalFailed > 0 {
		return fmt.Errorf(
			"bootstrap projection incomplete: %d work item(s) failed and were routed to retry/dead-letter; graph truth is not fully materialized",
			totalFailed,
		)
	}
	return nil
}

// errProjectorDrained is a sentinel indicating the work queue is empty.
var errProjectorDrained = errors.New("projector queue drained")

// errProjectorItemFailed is a sentinel indicating a single work item failed and
// was routed to the queue Fail path (retry/dead-letter). The worker counts it
// and continues; it never cancels siblings. It is not fatal to the run, but the
// drain reports the run incomplete if any item failed, so bootstrap does not
// claim clean completion while work is deferred to retry (#4464 review).
var errProjectorItemFailed = errors.New("projector work item failed (isolated)")

// isolateBootstrapProjectorFailure routes a per-item projection failure to the
// queue Fail path (retry/dead-letter) and isolates it, so the worker continues
// and sibling workers are not aborted by a shared-context cancel (#4464). A
// genuine shutdown cancellation (parent context canceled) is not dead-lettered;
// the claim is left to be reclaimed on restart. A per-write timeout leaves the
// parent context healthy (ctx.Err() == nil) and falls through to the Fail path.
// It returns errProjectorItemFailed on a routed (isolated) failure, nil on a
// shutdown cancellation, and a fatal error only when the Fail-path write itself
// failed.
func isolateBootstrapProjectorFailure(
	ctx context.Context,
	workSink projector.ProjectorWorkSink,
	work projector.ScopeGenerationWork,
	workerID int,
	cause error,
	span trace.Span,
	logger *slog.Logger,
	recordFailed func(),
) error {
	if ctx.Err() != nil && (errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded)) {
		// Shutdown, not a projection failure: no Fail runs and the lease
		// expires, so record shutdown_canceled like the projector service.
		recordBootstrapShutdownCanceled(ctx, work, workerID, cause, span, logger)
		return nil
	}
	// Record the failed outcome only once Fail confirms this attempt still owns
	// the item; a lost claim is dropped and the owner records the real outcome.
	failErr := workSink.Fail(ctx, work, cause)
	if dropLostBootstrapClaim(ctx, work, workerID, failErr, "fail", span, logger) {
		return nil
	}
	recordFailed()
	if failErr != nil {
		return fmt.Errorf("bootstrap projector fail item (worker %d): %w", workerID, errors.Join(cause, failErr))
	}
	return errProjectorItemFailed
}

// drainProjectorWorkItem processes a single projection work item with full
// OTEL tracing, metric recording, and structured logging.
func drainProjectorWorkItem(
	ctx context.Context,
	workSource projector.ProjectorWorkSource,
	factStore projector.FactStore,
	runner projector.ProjectionRunner,
	workSink projector.ProjectorWorkSink,
	baselineFence projector.DeltaBaselineFence,
	writeMarker projector.ProjectionWriteMarker,
	heartbeater projector.ProjectorWorkHeartbeater,
	heartbeatInterval time.Duration,
	workerID int,
	completed *atomic.Int64,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	// Claim
	work, ok, err := claimProjectorWork(ctx, workSource, workerID, logger, instruments)
	if err != nil {
		return err
	}
	if !ok {
		return errProjectorDrained
	}

	// Start span for the full project cycle
	itemStart := time.Now()
	itemCtx := ctx
	var span trace.Span
	if tracer != nil {
		itemCtx, span = tracer.Start(
			ctx, telemetry.SpanProjectorRun,
			trace.WithAttributes(
				attribute.String("scope_id", work.Scope.ScopeID),
				attribute.String("generation_id", work.Generation.GenerationID),
				attribute.Int("worker_id", workerID),
			),
		)
	}

	if handled, err := preflightBootstrapDeltaBaseline(
		itemCtx, baselineFence, workSink, work, workerID, itemStart, span, instruments, logger,
	); handled {
		return err
	}
	heartbeatCtx, stopHeartbeat := startBootstrapProjectorHeartbeat(
		itemCtx,
		work,
		heartbeater,
		heartbeatInterval,
		workerID,
		logger,
	)
	defer func() {
		_ = stopHeartbeat()
	}()

	// Load facts. A delta loads over its #7797 union base, and the base id
	// from that same load widens the fact boundary in Project (#8779).
	loaded, loadErr := factStore.LoadProjectionFacts(heartbeatCtx, work)
	if loadErr == nil && loaded.FastPath {
		loaded, loadErr = projector.ResolveFastPathGraphFallback(heartbeatCtx, work, loaded, runner, factStore, logger)
	}
	var projectGeneration scope.ScopeGeneration
	if loadErr == nil {
		projectGeneration, loadErr = loaded.ProjectionGeneration(work.Generation)
	}
	factsForGeneration := loaded.Facts
	if loadErr != nil {
		if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
			if dropLostBootstrapClaim(itemCtx, work, workerID, heartbeatErr, "heartbeat", span, logger) {
				return nil
			}
			if errors.Is(heartbeatErr, failure.ErrWorkSuperseded) {
				recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "superseded", 0, nil, span, instruments, logger)
				return nil
			}
			loadErr = errors.Join(loadErr, heartbeatErr)
		} else if handled, err := refuseBootstrapDeltaUnionBaseMissing(
			itemCtx, baselineFence, workSink, work, workerID, itemStart, loadErr, span, instruments, logger,
		); handled {
			return err
		}
		return isolateBootstrapProjectorFailure(itemCtx, workSink, work, workerID, loadErr, span, logger, func() {
			recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "failed", 0, loadErr, span, instruments, logger)
		})
	}
	if handled, err := markBootstrapProjectionWriteStarted(
		itemCtx, heartbeatCtx, writeMarker, workSink, work, workerID, itemStart, stopHeartbeat, span, instruments, logger,
	); handled {
		return err
	}

	// Project
	result, projectErr := runner.Project(loaded.WithProjectionContext(heartbeatCtx), work.Scope, projectGeneration, factsForGeneration)
	if projectErr != nil {
		if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
			if dropLostBootstrapClaim(itemCtx, work, workerID, heartbeatErr, "heartbeat", span, logger) {
				return nil
			}
			if errors.Is(heartbeatErr, failure.ErrWorkSuperseded) {
				recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "superseded", len(factsForGeneration), nil, span, instruments, logger)
				return nil
			}
			projectErr = errors.Join(projectErr, heartbeatErr)
		}
		return isolateBootstrapProjectorFailure(itemCtx, workSink, work, workerID, projectErr, span, logger, func() {
			recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "failed", len(factsForGeneration), projectErr, span, instruments, logger)
		})
	}
	if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
		if dropLostBootstrapClaim(itemCtx, work, workerID, heartbeatErr, "heartbeat", span, logger) {
			return nil
		}
		if errors.Is(heartbeatErr, failure.ErrWorkSuperseded) {
			recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "superseded", len(factsForGeneration), nil, span, instruments, logger)
			return nil
		}
		return isolateBootstrapProjectorFailure(itemCtx, workSink, work, workerID, heartbeatErr, span, logger, func() {
			recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "failed", len(factsForGeneration), heartbeatErr, span, instruments, logger)
		})
	}

	// Ack failure is fatal, not routed to Fail: Project already committed, so
	// Fail could dead-letter successful work (#4464). A busy scope retries with
	// lease renewal; superseded, lost, or shutdown-deferred work is dropped.
	onDeferred := bootstrapAckDeferredLogger(itemCtx, work, workerID, logger)
	if ackErr := projector.AckWhenScopeFree(itemCtx, workSink, heartbeater, instruments, work, result, 0, onDeferred); ackErr != nil {
		if dropLostBootstrapClaim(itemCtx, work, workerID, ackErr, "ack", span, logger) ||
			dropDeferredBootstrapAck(itemCtx, work, workerID, ackErr, span, logger) ||
			endRefusedBootstrapDelta(ackErr, span) {
			return nil
		}
		if errors.Is(ackErr, failure.ErrWorkSuperseded) {
			recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "superseded", len(factsForGeneration), nil, span, instruments, logger)
			return nil
		}
		recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "failed", len(factsForGeneration), ackErr, span, instruments, logger)
		return fmt.Errorf("bootstrap projector ack (worker %d): %w", workerID, ackErr)
	}

	completed.Add(1)
	recordBootstrapProjectionResult(itemCtx, work, workerID, itemStart, "succeeded", len(factsForGeneration), nil, span, instruments, logger)
	return nil
}

type bootstrapProjectorHeartbeatStop func() error

// startBootstrapProjectorHeartbeat renews bootstrap projector leases during
// long source-local graph writes so a still-running worker is not re-claimed.
func startBootstrapProjectorHeartbeat(
	ctx context.Context,
	work projector.ScopeGenerationWork,
	heartbeater projector.ProjectorWorkHeartbeater,
	interval time.Duration,
	workerID int,
	logger *slog.Logger,
) (context.Context, bootstrapProjectorHeartbeatStop) {
	if heartbeater == nil || interval <= 0 {
		return ctx, func() error { return nil }
	}

	heartbeatCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		var heartbeatErr error
		for {
			select {
			case <-heartbeatCtx.Done():
				done <- heartbeatErr
				return
			case <-ticker.C:
				if err := heartbeater.Heartbeat(heartbeatCtx, work); err != nil {
					if heartbeatCtx.Err() != nil && errors.Is(err, heartbeatCtx.Err()) {
						done <- nil
						return
					}
					heartbeatErr = fmt.Errorf("heartbeat bootstrap projector work: %w", err)
					// The drain logs an expected claim loss at WARN and a routine
					// supersede at INFO (#7389); neither may page.
					if logger != nil && !errors.Is(err, failure.ErrWorkClaimLost) &&
						!errors.Is(err, failure.ErrWorkSuperseded) {
						scopeAttrs := telemetry.ScopeAttrs(work.Scope.ScopeID, work.Generation.GenerationID, work.Scope.SourceSystem)
						logAttrs := make([]any, 0, len(scopeAttrs)+5)
						for _, attr := range scopeAttrs {
							logAttrs = append(logAttrs, attr)
						}
						logAttrs = append(
							logAttrs,
							log.WorkerID(strconv.Itoa(workerID)),
							slog.Duration("heartbeat_interval", interval),
							telemetry.PhaseAttr(telemetry.PhaseProjection),
							telemetry.FailureClassAttr("lease_heartbeat_failure"),
							log.Err(heartbeatErr),
						)
						logger.ErrorContext(heartbeatCtx, "bootstrap projector lease heartbeat failed", logAttrs...)
					}
					cancel()
				}
			}
		}
	}()

	var once sync.Once
	return heartbeatCtx, func() error {
		var heartbeatErr error
		once.Do(func() {
			cancel()
			heartbeatErr = <-done
		})
		return heartbeatErr
	}
}

// recordBootstrapProjectionResult records metrics and logs for a single
// projection work item, matching the pattern in projector.Service.
func recordBootstrapProjectionResult(
	ctx context.Context,
	work projector.ScopeGenerationWork,
	workerID int,
	start time.Time,
	status string,
	factCount int,
	err error,
	span trace.Span,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) {
	duration := time.Since(start).Seconds()

	if instruments != nil {
		instruments.ProjectorRunDuration.Record(ctx, duration, metric.WithAttributes(
			telemetry.AttrScopeKind(string(work.Scope.ScopeKind)),
		))
		instruments.ProjectionsCompleted.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrScopeKind(string(work.Scope.ScopeKind)),
			attribute.String("status", status),
		))
	}

	if span != nil {
		span.SetAttributes(
			attribute.Int("fact_count", factCount),
			attribute.String("status", status),
		)
		if err != nil {
			span.RecordError(err)
		}
		span.End()
	}

	if logger != nil {
		scopeAttrs := telemetry.ScopeAttrs(work.Scope.ScopeID, work.Generation.GenerationID, work.Scope.SourceSystem)
		logAttrs := make([]any, 0, len(scopeAttrs)+5)
		for _, a := range scopeAttrs {
			logAttrs = append(logAttrs, a)
		}
		logAttrs = append(
			logAttrs,
			log.WorkerID(strconv.Itoa(workerID)),
			log.Status(status),
			slog.Int("fact_count", factCount),
			slog.Float64("duration_seconds", duration),
			telemetry.PhaseAttr(telemetry.PhaseProjection),
		)
		if err != nil {
			logAttrs = append(logAttrs, log.Err(err))
			logAttrs = append(logAttrs, telemetry.FailureClassAttr("projection_failure"))
			logger.ErrorContext(ctx, "bootstrap projection failed", logAttrs...)
			return
		}
		message := "bootstrap projection succeeded"
		if status == "superseded" {
			message = "bootstrap projection superseded by newer generation"
		}
		logger.InfoContext(ctx, message, logAttrs...)
	}
}
