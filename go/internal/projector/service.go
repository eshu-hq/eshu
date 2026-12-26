// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector //nolint:dirgate // Root owns the projector Service runtime loop; service/ owns only service-catalog reducer-intent routing.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	defaultPollInterval                = time.Second
	defaultProjectorAckShutdownTimeout = 5 * time.Second
)

// ProjectorWorkSource claims one scope generation at a time.
type ProjectorWorkSource interface {
	Claim(context.Context) (ScopeGenerationWork, bool, error)
}

// FactStore loads source-local facts for a claimed scope generation. A delta
// generation may load overlaid on its #7797 union base; the result names that
// base so Project accepts exactly its rows (#8779).
type FactStore interface {
	LoadProjectionFacts(context.Context, ScopeGenerationWork) (ProjectionFacts, error)
}

// ProjectionRunner projects one scope generation worth of facts.
type ProjectionRunner interface {
	Project(context.Context, scope.IngestionScope, scope.ScopeGeneration, []facts.Envelope) (runtime.Result, error)
}

// ProjectorWorkSink acknowledges or fails claimed projector work.
type ProjectorWorkSink interface {
	Ack(context.Context, ScopeGenerationWork, runtime.Result) error
	Fail(context.Context, ScopeGenerationWork, error) error
}

// ProjectorWorkHeartbeater renews a claimed projector work item while a worker
// is still actively loading facts or projecting the generation.
type ProjectorWorkHeartbeater interface {
	Heartbeat(context.Context, ScopeGenerationWork) error
}

// FactCounter returns the fact count for a scope generation without loading data.
// Used by the large-generation semaphore to classify repos before loading.
type FactCounter interface {
	CountFacts(ctx context.Context, scopeID, generationID string) (int, error)
}

// Service coordinates the projector work loop without owning projection logic.
type Service struct {
	PollInterval       time.Duration
	WorkSource         ProjectorWorkSource
	FactStore          FactStore
	Runner             ProjectionRunner
	WorkSink           ProjectorWorkSink
	Heartbeater        ProjectorWorkHeartbeater
	DeltaBaselineFence DeltaBaselineFence // required; processWork runs it before anything else (#7319)
	// WriteMarker is required; processWork runs it after LoadFacts and before
	// the first graph or content write (#7389).
	WriteMarker ProjectionWriteMarker
	// HeartbeatInterval controls how often a claimed projector work item renews
	// its lease while projection is still running. Zero means no heartbeats.
	HeartbeatInterval time.Duration
	Wait              func(context.Context, time.Duration) error
	// Now is the clock the idle backoff reads; nil means time.Now. Tests inject one.
	Now                  func() time.Time
	Tracer               trace.Tracer           // optional
	Instruments          *telemetry.Instruments // optional
	Logger               *slog.Logger           // optional
	Workers              int                    // concurrent worker count; 0 or 1 means sequential
	SourcePacer          SourcePacer            // optional; releases a slowed source's claim before any write (#10882 F8)
	AdmissionPrechecker  AdmissionPrechecker    // optional; fails fast before fact load on global admission deferral (#11435)
	WorkWake             WorkWakeSource         // optional; LISTEN/NOTIFY push-wake (#11941)
	FallbackPollInterval time.Duration          // optional; 2s–5s safety-net poll when WorkWake != nil

	// Large-generation semaphore: limits how many large repos can be
	// projected concurrently while letting small/medium repos proceed
	// without blocking. Mirrors the collector-layer pattern in GitSource.
	FactCounter           FactCounter // optional; enables large-gen semaphore
	LargeGenThreshold     int         // fact count above which semaphore is required; 0 = 10000
	LargeGenMaxConcurrent int         // max concurrent large generations; 0 = 2
	largeSem              chan struct{}
}

// Run polls for projector work until the context is canceled.
func (s Service) Run(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}

	if s.Logger != nil {
		s.Logger.Info("starting projector", slog.Int("workers", s.Workers))
	}

	runCtx, stopWake := context.WithCancel(ctx)
	waitWake := s.startWorkWake(runCtx)
	defer func() {
		stopWake()
		waitWake()
	}()

	if s.Workers <= 1 {
		return s.runSequential(runCtx)
	}
	return s.runConcurrent(runCtx)
}

// runSequential processes work one at a time. Consecutive empty polls back
// the wait off exponentially to maxProjectorPollInterval; a claimed item
// resets the counter before processing, and a claim conflict waits one base
// interval without touching it (contention is not emptiness).
func (s Service) runSequential(ctx context.Context) error {
	consecutiveEmpty := 0
	for {
		claimStart := time.Now()
		work, ok, err := s.WorkSource.Claim(ctx)
		if s.Instruments != nil {
			s.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
				attribute.String("queue", "projector"),
			))
		}
		if err != nil {
			if projectorClaimCanceled(ctx, err) {
				return nil
			}
			if s.recoverClaimConflict(ctx, err, 0) {
				continue
			}
			return fmt.Errorf("claim projector work: %w", err)
		}
		if !ok {
			consecutiveEmpty++
			if err := s.waitSequentialIdle(ctx, consecutiveEmpty); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("wait for projector work: %w", err)
			}
			continue
		}

		consecutiveEmpty = 0
		if err := s.processWork(ctx, work, 0); err != nil {
			return err
		}
	}
}

// runConcurrent spawns N worker goroutines that compete for projector work.
// Each worker independently claims, processes, and acknowledges work. On first
// fatal error (Claim or Ack failure), the shared context is canceled to drain
// siblings promptly. A claim that returns failure.ErrWorkClaimConflict is not
// fatal: the worker waits one poll interval and claims again.
func (s Service) runConcurrent(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	// The first claim after the whole process was idle wakes its sleeping workers, and
	// while any worker is claiming every worker keeps polling at the base interval (#11186).
	wake := newIdleWake(s.pollInterval(), s.now)
	activity := newProcessActivity(s.now)
	// Under push-wake exactly one idle worker holds the fallback safety-net
	// timer at a time; the rest park until a handoff, a push-wake, or shutdown
	// (#11941 Defect A). Parallel projection itself is untouched.
	proberGate := newFallbackProberGate()
	s.bridgeWorkWake(ctx, &wg, wake)

	for i := 0; i < s.Workers; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			consecutiveEmpty := 0
			var fallbackArmed bool
			for {
				if ctx.Err() != nil {
					return
				}

				// Read before the claim: a wake that lands between the claim and
				// the sleep must still end that sleep.
				woken := wake.channel()
				claimStart := time.Now()
				work, ok, err := s.WorkSource.Claim(ctx)
				if s.Instruments != nil {
					s.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
						attribute.String("queue", "projector"),
					))
				}
				if err != nil {
					if projectorClaimCanceled(ctx, err) {
						return
					}
					if s.recoverClaimConflict(ctx, err, workerID) {
						continue
					}
					mu.Lock()
					errs = append(errs, fmt.Errorf("claim projector work (worker %d): %w", workerID, err))
					mu.Unlock()
					cancel()
					return
				}
				if !ok {
					consecutiveEmpty++
					if activity.active() {
						consecutiveEmpty = 1 // pool is active: poll at the base interval; the sequence restarts when it goes quiet
					}
					var fellBack bool
					err = s.waitConcurrentIdleGated(ctx, consecutiveEmpty, woken, proberGate, &fellBack)
					if err != nil {
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
							return
						}
						mu.Lock()
						errs = append(errs, fmt.Errorf("wait for projector work (worker %d): %w", workerID, err))
						mu.Unlock()
						cancel()
						return
					}
					fallbackArmed = fellBack
					continue
				}

				wasIdle := activity.noteClaim()
				if fallbackArmed {
					// The fallback prober found work after a possibly
					// dropped NOTIFY: wake every idle sibling at once, even
					// while the pool is active, so a multi-item burst runs
					// concurrently instead of serializing through one prober.
					wake.broadcastNow()
					if wasIdle {
						s.recordIdleWake(ctx, workerID)
					}
				} else if wasIdle && wake.broadcast() {
					s.recordIdleWake(ctx, workerID)
				}
				fallbackArmed = false
				consecutiveEmpty = 0
				if err := s.processWork(ctx, work, workerID); err != nil {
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
	return errors.Join(errs...)
}

func (s Service) processWork(ctx context.Context, work ScopeGenerationWork, workerID int) error {
	start := time.Now()
	workCtx := ctx

	if s.Tracer != nil {
		var span trace.Span
		workCtx, span = s.Tracer.Start(workCtx, telemetry.SpanProjectorRun)
		defer span.End()
	}
	if handled, err := s.preflightDeltaBaseline(workCtx, work, start, workerID); handled {
		return err
	}
	if handled, err := s.releaseIfSourcePaced(workCtx, work, workerID); handled {
		return err
	}
	if handled, err := s.preflightAdmission(workCtx, work, start, workerID); handled {
		return err
	}
	projectCtx, stopHeartbeat := s.startHeartbeat(workCtx, work, workerID)
	defer func() {
		_ = stopHeartbeat()
	}()

	// Large-generation semaphore: count facts first, acquire sem if large.
	releaseSem := s.acquireLargeGenSem(projectCtx, work, workerID)
	if releaseSem != nil {
		defer releaseSem()
	}

	loadStart := time.Now()
	loaded, err := s.FactStore.LoadProjectionFacts(projectCtx, work)
	var projectGeneration scope.ScopeGeneration
	if err == nil {
		projectGeneration, err = loaded.ProjectionGeneration(work.Generation)
	}
	factsForGeneration := loaded.Facts
	if err != nil {
		var baseMissing *DeltaBaseMissingError
		if errors.As(err, &baseMissing) {
			if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
				if s.recordSupersededWork(workCtx, work, start, 0, heartbeatErr, workerID) ||
					s.recordClaimLostWork(workCtx, work, start, 0, heartbeatErr, "heartbeat", workerID) {
					return nil
				}
				return errors.Join(err, heartbeatErr)
			}
			if handled, refuseErr := s.refuseDeltaUnionBaseMissing(workCtx, work, start, workerID, baseMissing); handled {
				return refuseErr
			}
		}
		if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
			if s.recordSupersededWork(workCtx, work, start, 0, heartbeatErr, workerID) ||
				s.recordClaimLostWork(workCtx, work, start, 0, heartbeatErr, "heartbeat", workerID) {
				return nil
			}
			return errors.Join(err, heartbeatErr)
		}
		if projectorShutdownCanceled(workCtx, err) {
			s.recordProjectionShutdownCanceled(workCtx, work, start, 0, err, workerID)
			return nil
		}
		return s.failWork(workCtx, work, start, 0, err, workerID)
	}
	s.recordWorkStage(projectCtx, work, "load_facts", loadStart, len(factsForGeneration), workerID)
	if mode := loaded.EffectiveProjectionMode(); mode != "" && s.Instruments != nil && s.Instruments.ProjectorDeltaProjectionDuration != nil {
		s.Instruments.ProjectorDeltaProjectionDuration.Record(projectCtx, time.Since(loadStart).Seconds(), metric.WithAttributes(
			attribute.String("mode", mode),
			attribute.String("stage", telemetry.DeltaProjectionStageLoadFacts),
		))
	}
	if handled, err := s.markProjectionWriteStarted(workCtx, projectCtx, work, stopHeartbeat, start, workerID); handled {
		return err
	}

	projectStart := time.Now()
	scopeValue := work.Scope
	// The raw count, not the count since the last replay or re-open: any
	// earlier claim of this row may have written the graph, so cleanup must
	// run (#11185 keeps the count across re-opens).
	if work.AttemptCount > 1 {
		scopeValue.PreviousGenerationExists = true
	}
	runCtx := loaded.WithProjectionContext(projectCtx)
	result, err := s.Runner.Project(runCtx, scopeValue, projectGeneration, factsForGeneration)
	if err != nil {
		if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
			if s.recordSupersededWork(workCtx, work, start, len(factsForGeneration), heartbeatErr, workerID) ||
				s.recordClaimLostWork(workCtx, work, start, len(factsForGeneration), heartbeatErr, "heartbeat", workerID) {
				return nil
			}
			return errors.Join(err, heartbeatErr)
		}
		if projectorShutdownCanceled(workCtx, err) {
			s.recordProjectionShutdownCanceled(workCtx, work, start, len(factsForGeneration), err, workerID)
			return nil
		}
		return s.failWork(workCtx, work, start, len(factsForGeneration), err, workerID)
	}
	s.recordWorkStage(projectCtx, work, "project_generation", projectStart, len(factsForGeneration), workerID)
	if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
		if s.recordSupersededWork(workCtx, work, start, len(factsForGeneration), heartbeatErr, workerID) ||
			s.recordClaimLostWork(workCtx, work, start, len(factsForGeneration), heartbeatErr, "heartbeat", workerID) {
			return nil
		}
		return heartbeatErr
	}

	ackCtx := context.WithoutCancel(workCtx)
	onDeferred := s.ackDeferredLogger(ackCtx, work, workerID)
	if err := AckWhenScopeFree(workCtx, s.WorkSink, s.Heartbeater, s.Instruments, work, result, 0, onDeferred); err != nil {
		if s.recordSupersededWork(ackCtx, work, start, len(factsForGeneration), err, workerID) ||
			s.recordClaimLostWork(ackCtx, work, start, len(factsForGeneration), err, "ack", workerID) ||
			s.recordAckAbandoned(workCtx, work, start, len(factsForGeneration), err, workerID) {
			return nil
		}
		s.recordProjectionResult(ackCtx, work, start, "ack_failed", len(factsForGeneration), err, workerID)
		return fmt.Errorf("ack projector work: %w", err)
	}

	s.recordProjectionResult(ackCtx, work, start, "succeeded", len(factsForGeneration), nil, workerID)
	return nil
}

// projectorAckContext lets a completed projection publish its durable queue ack
// during owner shutdown without inheriting a canceled worker context.
func projectorAckContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), defaultProjectorAckShutdownTimeout)
}

func projectorClaimCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// InitLargeGenSemaphore sets up the large-generation semaphore. Call after
// setting FactCounter, LargeGenThreshold, and LargeGenMaxConcurrent.
func (s *Service) InitLargeGenSemaphore() {
	if s.FactCounter == nil {
		return
	}
	maxConcurrent := s.LargeGenMaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	s.largeSem = make(chan struct{}, maxConcurrent)
}

func (s Service) largeGenThreshold() int {
	if s.LargeGenThreshold <= 0 {
		return 10000
	}
	return s.LargeGenThreshold
}

func (s Service) acquireLargeGenSem(ctx context.Context, work ScopeGenerationWork, workerID int) func() {
	if s.FactCounter == nil || s.largeSem == nil {
		return nil
	}

	count, err := s.FactCounter.CountFacts(ctx, work.Scope.ScopeID, work.Generation.GenerationID)
	if err != nil {
		// On error, skip semaphore (don't block).
		if s.Logger != nil {
			s.Logger.WarnContext(
				ctx, "fact count failed, skipping large-gen semaphore",
				log.Err(err),
				log.WorkerID(fmt.Sprintf("%d", workerID)),
			)
		}
		return nil
	}

	if count <= s.largeGenThreshold() {
		return nil // small/medium repo, no semaphore needed
	}

	if s.Logger != nil {
		scopeAttrs := telemetry.ScopeAttrs(work.Scope.ScopeID, work.Generation.GenerationID, work.Scope.SourceSystem)
		logAttrs := make([]any, 0, len(scopeAttrs)+3)
		for _, a := range scopeAttrs {
			logAttrs = append(logAttrs, a)
		}
		logAttrs = append(
			logAttrs,
			slog.Int("fact_count", count),
			slog.Int("threshold", s.largeGenThreshold()),
			log.WorkerID(fmt.Sprintf("%d", workerID)),
		)
		s.Logger.InfoContext(ctx, "large generation detected, acquiring semaphore", logAttrs...)
	}

	// Record semaphore wait time.
	waitStart := time.Now()
	select {
	case s.largeSem <- struct{}{}:
		if s.Instruments != nil {
			s.Instruments.LargeRepoSemaphoreWait.Record(ctx, time.Since(waitStart).Seconds())
		}
		if s.Logger != nil {
			s.Logger.InfoContext(
				ctx, "large generation semaphore acquired",
				slog.Int("fact_count", count),
				log.WorkerID(fmt.Sprintf("%d", workerID)),
			)
		}
		return func() { <-s.largeSem }
	case <-ctx.Done():
		return nil
	}
}

func (s Service) validate() error {
	if s.WorkSource == nil {
		return errors.New("work source is required")
	}
	if s.FactStore == nil {
		return errors.New("fact store is required")
	}
	if s.Runner == nil {
		return errors.New("runner is required")
	}
	if s.WorkSink == nil {
		return errors.New("work sink is required")
	}
	if s.DeltaBaselineFence == nil {
		return errDeltaBaselineFenceMissing
	}
	if s.WriteMarker == nil {
		return errWriteMarkerMissing
	}
	return nil
}
