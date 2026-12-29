// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Source yields one collected scope generation at a time for durable commit.
type Source interface {
	Next(context.Context) (CollectedGeneration, bool, error)
}

// CollectedGeneration is one repo-scoped source generation gathered by the
// collector boundary. Facts are streamed through a channel so memory stays
// proportional to the batch size, not the total number of facts per repo.
type CollectedGeneration struct {
	Scope      scope.IngestionScope
	Generation scope.ScopeGeneration
	Facts      <-chan facts.Envelope
	// EstimatedFactCount is a conservative pre-computed estimate from metadata
	// counts. Use FactCount() for the best available count; see its doc for the
	// exact-vs-conservative-floor semantics after the stream drains.
	EstimatedFactCount int
	// FactCountAtomic is set by streaming collectors that emit through a
	// goroutine. The goroutine increments it per emitted envelope; after the
	// Facts channel is drained, Load() returns the exact total.
	FactCountAtomic *atomic.Int64
	// FactStreamErr reports asynchronous fact stream failures after Facts has
	// closed. Committers that receive this callback must check it before
	// committing durable state.
	FactStreamErr func() error
	// Unchanged means a claimed source proved the work item has no new facts to
	// commit, but the durable claim should still be completed.
	Unchanged bool
	// DiscoveryAdvisory is optional focused-run tuning evidence for the
	// collected repository. It is not persisted with facts.
	DiscoveryAdvisory *DiscoveryAdvisoryReport
	// StateWriter, when set, persists collector-owned state in the commit
	// transaction of this generation (#8943). Only ClaimedService honors it,
	// through a committer implementing StateClaimedCommitter (or
	// UnchangedStateClaimedCommitter when Unchanged is true); the unclaimed
	// Service refuses a generation that sets it instead of dropping the state.
	StateWriter GenerationStateWriter
	// FreshnessSkipStateWriter, when set, persists collector-owned state only
	// when a claimed commit is short-circuited by a freshness-hint duplicate
	// skip (never on finalized-generation replay or refusal). ClaimedService
	// executes it through UnchangedStateClaimedCommitter, keeping StateWriter's
	// existing invariants intact for NVD, GHSA, and carry writers.
	FreshnessSkipStateWriter GenerationStateWriter
	// OnCommitted, when set, runs after the generation commits durably and is
	// not refused by a commit guard (for example, persisting a staged
	// filesystem delta manifest). Errors are logged and do not fail the
	// already-committed generation.
	OnCommitted func(context.Context) error
}

// FactCount returns the best available fact count as max(atomic streamed count,
// EstimatedFactCount). While a streaming goroutine is active the atomic starts
// at 0 and is incremented per emitted envelope, so before the first send this
// returns the estimate (a conservative floor rather than 0). After the Facts
// channel drains the atomic holds the exact number of emitted facts:
//   - Under normal operation every estimated item emits at least one fact, so
//     the drained atomic is >= the estimate and this returns the exact count.
//   - If emit-time skips reduce the true count below the estimate (e.g. a
//     content file's os.ReadFile fails after the estimate counted it, or an
//     emitter returns early), this returns the estimate floor — a conservative
//     over-count, matching the prior "estimated total" semantics rather than
//     silently reporting fewer facts than were counted.
//
// The value is observability-only (a log field and the
// eshu_dp_workflow_claim_facts_emitted_total counter); it is never a
// correctness or completeness gate.
func (cg CollectedGeneration) FactCount() int {
	if cg.FactCountAtomic != nil {
		atomicVal := int(cg.FactCountAtomic.Load())
		if atomicVal > cg.EstimatedFactCount {
			return atomicVal
		}
	}
	return cg.EstimatedFactCount
}

// FactsFromSlice creates a CollectedGeneration with facts from a pre-built
// slice. The returned channel is pre-filled and closed, so it can be consumed
// immediately without a background goroutine. Used in tests and for small
// fact sets where streaming overhead isn't warranted.
func FactsFromSlice(
	s scope.IngestionScope,
	g scope.ScopeGeneration,
	envs []facts.Envelope,
) CollectedGeneration {
	ch := make(chan facts.Envelope, len(envs))
	for _, e := range envs {
		ch <- e
	}
	close(ch)
	return CollectedGeneration{Scope: s, Generation: g, Facts: ch, EstimatedFactCount: len(envs)}
}

// Committer owns the collector durable write boundary.
type Committer interface {
	CommitScopeGeneration(
		context.Context,
		scope.IngestionScope,
		scope.ScopeGeneration,
		<-chan facts.Envelope,
	) error
}

// StreamErrorCommitter persists generations and can fail the same transaction
// if a producer reports a fact stream error after closing the fact channel.
type StreamErrorCommitter interface {
	CommitScopeGenerationWithStreamError(
		context.Context,
		scope.IngestionScope,
		scope.ScopeGeneration,
		<-chan facts.Envelope,
		func() error,
	) error
}

// ClaimedCommitter can verify workflow claim fencing in the same durable
// transaction that persists facts for a claimed collector item.
type ClaimedCommitter interface {
	CommitClaimedScopeGeneration(
		context.Context,
		workflow.ClaimMutation,
		scope.IngestionScope,
		scope.ScopeGeneration,
		<-chan facts.Envelope,
	) error
}

// StreamErrorClaimedCommitter persists claimed generations and can fail the
// same transaction if a producer reports a fact stream error after closing the
// fact channel.
type StreamErrorClaimedCommitter interface {
	CommitClaimedScopeGenerationWithStreamError(
		context.Context,
		workflow.ClaimMutation,
		scope.IngestionScope,
		scope.ScopeGeneration,
		<-chan facts.Envelope,
		func() error,
	) error
}

// Service coordinates collector-owned collection with the durable commit seam.
type Service struct {
	Source       Source
	Committer    Committer
	DeadLetters  GenerationDeadLetterSink // optional durable quarantine for commit failures
	PollInterval time.Duration
	// MaxConsecutiveQuarantines caps how many generations in a row may be
	// quarantined (QuarantinableError, dead-lettered) before Run stops with
	// ErrQuarantineCircuitOpen. Zero or negative means
	// DefaultMaxConsecutiveQuarantines.
	MaxConsecutiveQuarantines int
	// AfterBatchDrained runs once after the current source batch is exhausted,
	// via a real commit or the AfterEmptyBatchDrained escape (see shouldDrain
	// in Run). Its bool arg, hasCommitted, is true when a real commit landed
	// since the last drain, and for the escape's first-ever call in this
	// process's lifetime (the startupMaintenanceEscapeUsed once-latch in
	// Run); every later escape call reports false. A fleet-barrier caller
	// must forward this value so an empty shard opens a new barrier epoch at
	// most once per process and otherwise only joins one already open.
	AfterBatchDrained func(context.Context, bool) error
	// AfterEmptyBatchDrained also runs AfterBatchDrained when the current
	// source batch is exhausted without commits. The escape is LEVEL-gated on
	// this flag, not edge-gated on the last drain: it fires on EVERY idle
	// poll, so a shard that owns no repositories — or whose later generations
	// are all refused (#10084) — keeps arriving join-only for the lifetime of
	// the process, which is the #5852 fix carried forward: the earlier
	// edge-gated form arrived once at startup and then never again, stalling
	// every other shard on the barrier.
	//
	// Recurring arrivals are safe because only the first one may OPEN a
	// barrier epoch (see AfterBatchDrained's hasCommitted arg and the
	// startupMaintenanceEscapeUsed once-latch in Run); every later arrival can
	// only join an epoch already open, so a quiet fleet does not reopen one
	// per poll. Use only for runtimes that need configured empty shards to
	// participate in a fleet barrier, or for single-shard runtimes that may
	// never commit and need the escape's one startup pass because no commit
	// will ever trigger the drain hook (a collector-off ingester, #7665).
	AfterEmptyBatchDrained bool
	// Wait overrides how Run waits out a poll interval or a skipped-cycle
	// RetryAfter. Nil means a context-aware timer. A test injects its clock
	// here so the suite never sleeps; a cancelled context must return an
	// error, which Run treats as shutdown.
	Wait        func(context.Context, time.Duration) error
	Tracer      trace.Tracer           // optional — nil means no tracing
	Instruments *telemetry.Instruments // optional — nil means no metrics
	Logger      *slog.Logger           // optional — nil means no structured logging
}

// Run polls the source and commits each collected generation atomically.
func (s Service) Run(ctx context.Context) error {
	if s.Source == nil {
		return errors.New("collector source is required")
	}
	if s.Committer == nil {
		return errors.New("collector committer is required")
	}
	if s.PollInterval <= 0 {
		return errors.New("collector poll interval must be positive")
	}

	committedSinceDrain := false
	// drainSkips counts successive drains skipped on the fact-load budget
	// sentinel. It resets on the next clean drain; it is not advanced by
	// idle polls that never ran the hook.
	drainSkips := 0
	// startupMaintenanceEscapeUsed latches true on the first AfterBatchDrained
	// call in this process's lifetime, whatever leg drove it. That one call
	// reports hasCommitted=true so a shard that owns no repositories can still
	// open the fleet barrier's first epoch and get the one-time startup
	// maintenance pass every shard triggered on origin/main via its
	// emptyDrainObserved latch (#5852 P1 follow-up). Every later call reports
	// the shard's real commit status and stays join-only (see
	// DeferredMaintenanceBarrierConfig.HasCommitted), so a quiet fleet does
	// not reopen and rerun the corpus-wide maintenance pass on every idle
	// poll. A shard that committed and then goes idle or is only refused
	// (#10084) keeps arriving with false on every drain, which also closes
	// the documented idle-shard stall: an idle shard joins an epoch a peer
	// opened instead of stranding it.
	startupMaintenanceEscapeUsed := false
	// consecutiveQuarantines counts back-to-back quarantined generations; any
	// non-refused commit resets it (see service_quarantine.go).
	consecutiveQuarantines := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		collected, ok, observation, err := s.nextWithObservation(ctx)
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				s.endCollectorObserve(observation, nil)
				return nil
			}
			if skip, skippable := cycleSkipOf(err); skippable {
				// A failed discovery is not a drained batch: it must not run
				// AfterBatchDrained or spend the empty-batch escape latch. The
				// source's owner already counted the failure and capped it, so
				// the loop only waits and polls again (#8084).
				s.endCollectorObserve(observation, err)
				s.recordSkippedCycle(ctx, skip, err)
				if waitErr := s.wait(ctx, skip.delay(s.PollInterval)); waitErr != nil {
					return nil
				}
				continue
			}
			s.endCollectorObserve(observation, err)
			return fmt.Errorf("collect scope generation: %w", err)
		}
		if !ok {
			s.endCollectorObserve(observation, nil)
			// The escape is level-gated on the flag: every idle poll drains
			// while AfterEmptyBatchDrained is set, so a shard with nothing to
			// account for keeps arriving join-only (#10084).
			emptyBatchEscape := s.AfterEmptyBatchDrained
			shouldDrain := committedSinceDrain || emptyBatchEscape
			if shouldDrain && s.AfterBatchDrained != nil {
				hasCommitted := committedSinceDrain
				if !startupMaintenanceEscapeUsed {
					hasCommitted = true
					startupMaintenanceEscapeUsed = true
				}
				if err := s.AfterBatchDrained(ctx, hasCommitted); err != nil {
					// A budget-sentinel drain failure means a deferred-maintenance
					// fact load timed out; the inner degrade already parked it for
					// the next pass. Skip this pass without killing the pod: the
					// committed evidence is content-addressed and the next drain
					// reconverges. Consecutive skips never re-escalate to fatal;
					// the count resets on the next clean drain so a persistently
					// timing-out block is operator-visible instead of silently
					// tolerated. Any other drain error stays fatal.
					if errors.Is(err, backfill.ErrRelationshipFactLoadBudgetExceeded) {
						drainSkips++
						s.logDegradedDrain(ctx, err, drainSkips)
						committedSinceDrain = false
						if waitErr := s.wait(ctx, s.PollInterval); waitErr != nil {
							return nil
						}
						continue
					}
					return fmt.Errorf("after collector batch drained: %w", err)
				}
				committedSinceDrain = false
				drainSkips = 0
			}
			if err := s.wait(ctx, s.PollInterval); err != nil {
				return nil
			}
			continue
		}

		if observation.Context == nil {
			observation = s.startCollectorObserve(ctx)
		}
		s.annotateCollectorObserve(observation, collected)
		commitCtx, disposition := WithCommitDisposition(observation.Context)
		if commitErr := s.commitWithTelemetry(commitCtx, collected, observation.StartedAt); commitErr != nil {
			retryable := IsRetryable(commitErr)
			storeErr := s.recordGenerationDeadLetterOnly(observation.Context, collected, "commit_failure", commitErr)
			terminal := errors.Join(commitErr, storeErr)
			s.endCollectorObserve(observation, terminal)
			// A retryable commit failure is quarantined for durable replay and
			// must not tear down the collector (and, through compositeRunner,
			// the projector running alongside it). Continue polling so a
			// transient fault in one generation cannot stop ingestion. A
			// dead-letter store failure is fatal infrastructure breakage and
			// still propagates regardless of the commit error's class.
			//
			// Require an actual durable quarantine: s.DeadLetters must be
			// non-nil so there is a real replay record. Without a sink there is
			// nothing to replay; silently continuing would drop the commit error.
			if retryable && s.DeadLetters != nil && storeErr == nil {
				s.logRetryableCommit(observation.Context, collected, commitErr)
				if err := s.wait(ctx, s.PollInterval); err != nil {
					return nil
				}
				continue
			}
			// A quarantinable failure belongs to this repository alone:
			// dead-letter it and move straight to the next generation, up to
			// the consecutive cap. IsQuarantinable is false whenever any
			// infrastructure error rides along, so those stay fatal.
			if !retryable && IsQuarantinable(commitErr) && s.DeadLetters != nil && storeErr == nil {
				consecutiveQuarantines++
				s.recordQuarantine(observation.Context, collected, commitErr, consecutiveQuarantines)
				if consecutiveQuarantines > s.maxConsecutiveQuarantines() {
					return s.quarantineTrip(observation.Context, commitErr, consecutiveQuarantines)
				}
				continue
			}
			return terminal
		}
		// A refused generation was rolled back: it replays nothing, counts no
		// committed facts, and is not a commit for the drain latches (#10037, #10068).
		if _, refused := disposition.Refusal(); !refused {
			if err := s.completeGenerationDeadLetterReplay(observation.Context, collected); err != nil {
				s.endCollectorObserve(observation, err)
				return err
			}
			committedSinceDrain = true
			consecutiveQuarantines = 0
		}
		s.endCollectorObserve(observation, nil)
	}
}

// nextWithObservation, startCollectorObserve, annotateCollectorObserve, and
// endCollectorObserve live in service_observation.go, alongside the
// CollectorObservation/ObservedSource types they operate on.

// recordGenerationDeadLetterOnly quarantines a failed generation for durable
// replay and returns only the dead-letter store error. It returns nil when no
// dead-letter sink is configured or the record was written. The caller decides
// whether the originating commit error is fatal or retryable; a non-nil return
// here always signals fatal dead-letter infrastructure breakage.
func (s Service) recordGenerationDeadLetterOnly(
	ctx context.Context,
	collected CollectedGeneration,
	failureClass string,
	cause error,
) error {
	if s.DeadLetters == nil {
		return nil
	}

	record := GenerationDeadLetter{
		Scope:            collected.Scope,
		Generation:       collected.Generation,
		FailureClass:     failureClass,
		FailureMessage:   cause.Error(),
		PayloadReference: generationDeadLetterPayloadReference(collected.Scope, collected.Generation),
		DeadLetteredAt:   time.Now().UTC(),
	}
	if err := s.DeadLetters.RecordGenerationDeadLetter(ctx, record); err != nil {
		return fmt.Errorf("record generation dead-letter: %w", err)
	}
	return nil
}

// logDegradedDrain emits an operator-facing record that a drain hook failed on
// the fact-load budget sentinel, so this pass was skipped without tearing
// down the collector. consecutiveSkips counts successive skipped drains and
// resets on the next clean drain, so a persistently timing-out block shows up
// as a growing count rather than a silent stall.
func (s Service) logDegradedDrain(ctx context.Context, cause error, consecutiveSkips int) {
	if s.Logger == nil {
		return
	}
	s.Logger.WarnContext(ctx, "collector drain degraded; skipping this pass, continuing",
		telemetry.FailureClassAttr("collector_drain_degraded"),
		slog.Int("consecutive_skips", consecutiveSkips),
		log.Err(cause),
	)
}

// logRetryableCommit emits an operator-facing record that a transient commit
// failure was quarantined for durable replay and that the collector kept
// running instead of tearing down. It lets an operator distinguish a retried
// generation from a fatal teardown at 3 AM.
func (s Service) logRetryableCommit(ctx context.Context, collected CollectedGeneration, cause error) {
	if s.Logger == nil {
		return
	}
	scopeAttrs := telemetry.ScopeAttrs(
		collected.Scope.ScopeID,
		collected.Generation.GenerationID,
		collected.Scope.SourceSystem,
	)
	logAttrs := make([]any, 0, len(scopeAttrs)+4)
	for _, a := range scopeAttrs {
		logAttrs = append(logAttrs, a)
	}
	logAttrs = append(logAttrs, telemetry.PhaseAttr(telemetry.PhaseEmission))
	logAttrs = append(logAttrs, telemetry.FailureClassAttr("commit_retryable"))
	logAttrs = append(logAttrs, slog.Bool("retryable", true))
	logAttrs = append(logAttrs, log.Err(cause))
	s.Logger.WarnContext(ctx, "collector commit retryable; quarantined for replay, continuing", logAttrs...)
}

func (s Service) completeGenerationDeadLetterReplay(ctx context.Context, collected CollectedGeneration) error {
	completer, ok := s.DeadLetters.(GenerationDeadLetterReplayCompleter)
	if !ok {
		return nil
	}
	completionCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		generationDeadLetterReplayCompletionTimeout,
	)
	defer cancel()
	err := completer.CompleteGenerationDeadLetterReplay(completionCtx, GenerationDeadLetterReplayCompletion{
		Scope:       collected.Scope,
		Generation:  collected.Generation,
		CompletedAt: time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("complete generation replay: %w", err)
	}
	return nil
}

func waitForNextPoll(ctx context.Context, pollInterval time.Duration) error {
	timer := time.NewTimer(pollInterval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
