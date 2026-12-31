// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// ClaimControlStore is the workflow claim surface needed by a claim-aware
// collector runner.
type ClaimControlStore interface {
	ClaimNextEligible(context.Context, workflow.ClaimSelector, time.Time, time.Duration) (workflow.WorkItem, workflow.Claim, bool, error)
	HeartbeatClaim(context.Context, workflow.ClaimMutation) error
	CompleteClaim(context.Context, workflow.ClaimMutation) error
	ReleaseClaim(context.Context, workflow.ClaimMutation) error
	FailClaimRetryable(context.Context, workflow.ClaimMutation) error
	FailClaimTerminal(context.Context, workflow.ClaimMutation) error
}

var (
	errRetryableClaimRecorded = errors.New("retryable claim failure recorded")
	errTerminalClaimRecorded  = errors.New("terminal claim failure recorded")
)

// ClaimedSource resolves one already-claimed work item into a collected
// generation that can be committed through the normal collector path.
type ClaimedSource interface {
	NextClaimed(context.Context, workflow.WorkItem) (CollectedGeneration, bool, error)
}

// ErrSlotScopeTransport marks a claim-time scope query or CVE transport
// failure with fail-closed semantics: the run row is missing, its
// requested_scope_set is unparsable, or the claimed scope's entry is
// absent, ambiguous, or malformed (eshu-hq/eshu#9432 for queries,
// eshu-hq/eshu#9876 for CVE ids). Only an error wrapping this sentinel
// fails the claim terminal: the satellite never launches and the claim
// plane never retries, because retry cannot produce the entry. Any other
// resolver error — a store connection reset, a statement timeout, or any
// other DB fault — stays retryable so the claim plane retries the claim
// (eshu-hq/eshu#9730).
var ErrSlotScopeTransport = errors.New("slot scope transport failed")

// ErrClaimLeaseLost marks a claim context canceled because a background
// heartbeat renewal failed (lease lost, fenced away, or store renewal error)
// (#12854). Sources can inspect context.Cause(ctx) with errors.Is to
// distinguish lease-loss cancellation from execution timeout or shutdown.
var ErrClaimLeaseLost = errors.New("claim lease lost")

// FailureClassAttemptBudgetExhausted labels claims that the bounded retry
// guard routed to FailClaimTerminal after the work item's prior AttemptCount
// reached the configured MaxAttempts. The guard exists so a recurring
// retryable failure (stale fence, unauthorized API, blocked network) cannot
// drive workflow_claims.failed_retryable into the millions — the runtime
// shape seen in issue #612 before this guard landed.
const FailureClassAttemptBudgetExhausted = "attempt_budget_exhausted"

// ClaimedService runs a collector through durable workflow claims. It is an
// opt-in runner and does not replace the existing unclaimed ingester path.
//
// MaxAttempts is the bounded retry budget for one work item. When greater
// than zero, a retryable failure on a claim whose work item AttemptCount has
// already reached MaxAttempts is escalated to FailClaimTerminal with class
// FailureClassAttemptBudgetExhausted. MaxAttempts == 0 preserves the legacy
// unbounded behavior for callers that have not yet wired a budget.
type ClaimedService struct {
	ControlStore    ClaimControlStore
	ClaimDispatcher ClaimDispatcher
	Source          ClaimedSource
	// SourceResolver resolves the claim-aware source adapter for one dispatched
	// claim target (collector kind and instance id). When a ClaimDispatcher
	// selects targets across multiple collector families and instances, the
	// runner resolves the matching source per target. When nil, the single
	// Source is used for every claimed target (the single-family runner).
	// Resolution must consider the instance id, not just the kind, because some
	// claim-aware sources reject work whose CollectorInstanceID does not match
	// their configured instance.
	SourceResolver      func(target workflow.ClaimTarget) (ClaimedSource, bool)
	Committer           Committer
	DeadLetters         GenerationDeadLetterSink
	CollectorKind       scope.CollectorKind
	CollectorInstanceID string
	OwnerID             string
	ClaimIDFunc         func() string
	PollInterval        time.Duration
	ClaimLeaseTTL       time.Duration
	HeartbeatInterval   time.Duration
	// ClaimPacing, when set to an enabled config, paces grants on
	// per-domain depth first with global depth as the ceiling (#8470). The
	// control store must serve CheckClaimPacing (WorkflowControlStore
	// does); any other store claims unpaced. Nil (the default) claims with
	// no pacing consult.
	ClaimPacing *workflow.ClaimPacingConfig
	// SourceBackpressure, when set to an enabled config, slows grants when
	// the service's sources are behind on the reducer queue (#10882). The
	// control store must serve CheckSourceBackpressure
	// (WorkflowControlStore does); any other store claims unslowed. Nil
	// (the default) claims with no source consult.
	SourceBackpressure *workflow.SourceBackpressureConfig
	MaxAttempts        int
	Clock              func() time.Time
	Tracer             trace.Tracer
	Instruments        *telemetry.Instruments
	// Logger records fail-open pacing consults on the undispatched grant
	// path. Optional — nil means no structured logging.
	Logger *slog.Logger
}

// Run claims bounded work, emits facts through the existing commit boundary,
// and completes or releases the durable claim with fencing.
func (s ClaimedService) Run(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		claimID := strings.TrimSpace(s.ClaimIDFunc())
		if claimID == "" {
			return fmt.Errorf("claim id is required")
		}
		item, claim, target, found, err := s.claimNext(ctx, claimID)
		if err != nil {
			var deferral *workflow.ClaimPacingDeferral
			if errors.As(err, &deferral) {
				// A paced grant is flow control, not failure: no claim
				// was issued, so back off for the longer of the poll
				// interval and the grant delay on the existing
				// retry-after path, then claim again.
				if waitErr := waitForNextPoll(ctx, max(s.PollInterval, deferral.RetryAfterDelay())); waitErr != nil {
					return nil
				}
				continue
			}
			return fmt.Errorf("claim next %s work item: %w", s.claimedKindLabel(), err)
		}
		if !found {
			if err := waitForNextPoll(ctx, s.PollInterval); err != nil {
				return nil
			}
			continue
		}

		runner := s
		runner.CollectorKind = target.CollectorKind
		runner.CollectorInstanceID = target.CollectorInstanceID
		runner.Source, err = s.resolveClaimedSource(target)
		if err != nil {
			// The dispatcher selected a family with no registered source. Release
			// the held claim so the work is not stranded, then surface the
			// misconfiguration rather than processing with the wrong source.
			if releaseErr := s.ControlStore.ReleaseClaim(ctx, runner.claimMutation(item, claim)); releaseErr != nil {
				return fmt.Errorf("release unresolved %s claim: %w", target.CollectorKind, releaseErr)
			}
			return err
		}
		if err := runner.processClaimed(ctx, item, claim); err != nil {
			if errors.Is(err, errRetryableClaimRecorded) || errors.Is(err, errTerminalClaimRecorded) {
				continue
			}
			return err
		}
	}
}

func (s ClaimedService) validate() error {
	if s.ControlStore == nil {
		return errors.New("claim control store is required")
	}
	if s.Source == nil && s.SourceResolver == nil {
		return errors.New("a claimed source or source resolver is required")
	}
	if s.Committer == nil {
		return errors.New("collector committer is required")
	}
	if _, ok := s.Committer.(ClaimedCommitter); !ok {
		return errors.New("claim-aware collector committer must implement ClaimedCommitter")
	}
	if err := validateClaimPlaneFence(s.ControlStore, s.Committer); err != nil {
		return err
	}
	if s.ClaimDispatcher == nil {
		if strings.TrimSpace(string(s.CollectorKind)) == "" {
			return errors.New("collector kind is required")
		}
		if strings.TrimSpace(s.CollectorInstanceID) == "" {
			return errors.New("collector instance id is required")
		}
	}
	if strings.TrimSpace(s.OwnerID) == "" {
		return errors.New("owner id is required")
	}
	if s.ClaimIDFunc == nil {
		return errors.New("claim id function is required")
	}
	if s.PollInterval <= 0 {
		return errors.New("collector poll interval must be positive")
	}
	if s.ClaimLeaseTTL <= 0 {
		return errors.New("claim lease TTL must be positive")
	}
	if s.HeartbeatInterval <= 0 {
		return errors.New("claim heartbeat interval must be positive")
	}
	if s.HeartbeatInterval >= s.ClaimLeaseTTL {
		return errors.New("claim heartbeat interval must be less than lease TTL")
	}
	return nil
}

// ClaimPlaneFencedCommitter is implemented by a committer that can report
// whether it fences claimed commits against the extracted claim plane
// (#9376). ingestion.IngestionStore implements it; a wrapping committer
// forwards it with CommitterFencesClaimPlane.
type ClaimPlaneFencedCommitter interface {
	ClaimPlaneFenced() bool
}

// CommitterFencesClaimPlane reports whether committer fences claimed commits
// against the claim plane. A committer that does not implement
// ClaimPlaneFencedCommitter uses the in-tree fence.
func CommitterFencesClaimPlane(committer Committer) bool {
	fenced, ok := committer.(ClaimPlaneFencedCommitter)
	return ok && fenced.ClaimPlaneFenced()
}

// validateClaimPlaneFence refuses a control store and committer that fence
// different claim stores (#9376 D8). A claim the claim plane holds has no
// core claim row, so an in-tree committer would fail every commit's core
// heartbeat; a committer that pins on the plane would have every core-held
// claim refused as not_found.
func validateClaimPlaneFence(controlStore ClaimControlStore, committer Committer) error {
	_, planeStore := controlStore.(*claimplane.ClaimPlaneClient)
	fenced := CommitterFencesClaimPlane(committer)
	switch {
	case planeStore && !fenced:
		return errors.New("claim-plane control store requires a committer with the claim-plane commit fence " +
			"(ingestion.IngestionStore.ClaimPlane with the claim-plane client as Pinner)")
	case !planeStore && fenced:
		return errors.New("committer pins claims on the claim plane but the control store is the core Postgres control store")
	}
	return nil
}

// claimNext acquires one grant for the runner: through the fair dispatcher
// when one is wired, otherwise directly from the control store for the
// service's own family. A paced grant returns the pacing deferral with no
// claim issued, so the runner backs off on the retry-after path.
func (s ClaimedService) claimNext(
	ctx context.Context,
	claimID string,
) (workflow.WorkItem, workflow.Claim, workflow.ClaimTarget, bool, error) {
	if s.ClaimDispatcher != nil {
		item, claim, target, found, err := s.ClaimDispatcher.ClaimNext(ctx, s.OwnerID, claimID, s.now(), s.ClaimLeaseTTL)
		if err != nil {
			return workflow.WorkItem{}, workflow.Claim{}, workflow.ClaimTarget{}, false,
				fmt.Errorf("dispatch claim next: %w", err)
		}
		return item, claim, target, found, nil
	}
	target := workflow.ClaimTarget{
		CollectorKind:       s.CollectorKind,
		CollectorInstanceID: s.CollectorInstanceID,
	}
	selector := workflow.ClaimSelector{
		CollectorKind:       target.CollectorKind,
		CollectorInstanceID: target.CollectorInstanceID,
		OwnerID:             s.OwnerID,
		ClaimID:             claimID,
	}
	if deferral := s.pacingGrantDeferral(ctx, selector); deferral != nil {
		return workflow.WorkItem{}, workflow.Claim{}, target, false, deferral
	}
	if deferral := s.sourceBackpressureDeferral(ctx, selector); deferral != nil {
		return workflow.WorkItem{}, workflow.Claim{}, target, false, deferral
	}
	item, claim, found, err := s.ControlStore.ClaimNextEligible(ctx, selector, s.now(), s.ClaimLeaseTTL)
	if err != nil {
		return workflow.WorkItem{}, workflow.Claim{}, target, false,
			fmt.Errorf("claim next %s/%s work item: %w", target.CollectorKind, target.CollectorInstanceID, err)
	}
	return item, claim, target, found, nil
}

// pacingGrantDeferral consults depth pacing for the direct (undispatched)
// claim path. It returns nil when pacing is unconfigured, when the control
// store does not serve pacing consults, when the consult fails (fail open),
// or when the verdict is unpaced. A paced verdict returns the grant-delay
// deferral with no claim issued.
func (s ClaimedService) pacingGrantDeferral(
	ctx context.Context,
	selector workflow.ClaimSelector,
) *workflow.ClaimPacingDeferral {
	if s.ClaimPacing == nil || !s.ClaimPacing.Enabled() {
		return nil
	}
	checker, ok := s.ControlStore.(ClaimPacingChecker)
	if !ok || checker == nil {
		return nil
	}
	decision, err := checker.CheckClaimPacing(ctx, selector, *s.ClaimPacing, s.now())
	if err != nil {
		// A pacing consult failure fails open: an unavailable depth signal
		// is not evidence of a backlog, so the grant claims normally. The
		// debug record keeps the silence diagnosable.
		if s.Logger != nil {
			s.Logger.DebugContext(ctx, "pacing consult failed open",
				slog.String("domain", string(selector.CollectorKind)+"/"+selector.CollectorInstanceID),
				slog.String("error", err.Error()),
			)
		}
		return nil
	}
	if !decision.Paced {
		return nil
	}
	return &workflow.ClaimPacingDeferral{
		Signal:     decision.Signal,
		Domain:     decision.Domain,
		RetryAfter: decision.RetryAfter,
		Stuck:      decision.Stuck,
	}
}

// sourceBackpressureDeferral consults per-source reducer backpressure
// (#10882) for the direct (undispatched) claim path. It returns nil when
// slowing is unconfigured, when the control store does not serve the
// consult, when the consult fails (fail open), or when the verdict is
// unpaced. A slowed verdict returns the grant-delay deferral with no claim
// issued, so no attempt is consumed and the work item stays pending
// bit-for-bit until the source's queue clears.
func (s ClaimedService) sourceBackpressureDeferral(
	ctx context.Context,
	selector workflow.ClaimSelector,
) *workflow.ClaimPacingDeferral {
	if s.SourceBackpressure == nil || !s.SourceBackpressure.Enabled() {
		return nil
	}
	checker, ok := s.ControlStore.(SourceBackpressureChecker)
	if !ok || checker == nil {
		return nil
	}
	decision, err := checker.CheckSourceBackpressure(ctx, selector, *s.SourceBackpressure, s.now())
	if err != nil {
		if s.Logger != nil {
			s.Logger.DebugContext(ctx, "source backpressure consult failed open",
				slog.String("domain", string(selector.CollectorKind)+"/"+selector.CollectorInstanceID),
				slog.String("error", err.Error()),
			)
		}
		return nil
	}
	if !decision.Paced {
		return nil
	}
	return &workflow.ClaimPacingDeferral{
		Signal:     decision.Signal,
		Domain:     decision.Domain,
		RetryAfter: decision.RetryAfter,
		Stuck:      decision.Stuck,
	}
}

func (s ClaimedService) claimMutation(item workflow.WorkItem, claim workflow.Claim) workflow.ClaimMutation {
	return workflow.ClaimMutation{
		WorkItemID:         item.WorkItemID,
		ClaimID:            claim.ClaimID,
		FencingToken:       claim.FencingToken,
		OwnerID:            claim.OwnerID,
		ObservedAt:         s.now(),
		LeaseDuration:      s.ClaimLeaseTTL,
		ScopeID:            item.ScopeID,
		SourceRunID:        item.SourceRunID,
		GenerationID:       item.GenerationID,
		TenantID:           item.TenantID,
		WorkspaceID:        item.WorkspaceID,
		SubjectClass:       item.SubjectClass,
		PolicyRevisionHash: item.PolicyRevisionHash,
	}
}

func (s ClaimedService) resolvedCompletionMutation(
	mutation workflow.ClaimMutation,
	collected CollectedGeneration,
) (workflow.ClaimMutation, error) {
	if s.CollectorKind != scope.CollectorTerraformState {
		return mutation, nil
	}
	if err := collected.Generation.ValidateForScope(collected.Scope); err != nil {
		return workflow.ClaimMutation{}, fmt.Errorf("resolve terraform state claim identity: %w", err)
	}
	mutation.ResolvedScopeID = collected.Scope.ScopeID
	mutation.ResolvedAcceptanceUnitID = collected.Scope.ScopeID
	mutation.ResolvedSourceRunID = collected.Generation.GenerationID
	mutation.ResolvedGenerationID = collected.Generation.GenerationID
	return mutation, nil
}

func (s ClaimedService) processClaimed(ctx context.Context, item workflow.WorkItem, claim workflow.Claim) error {
	// Per-collector run duration: record on every return path so the operator
	// can see the long pole per collector_kind without joining claim-state tables.
	// startedAt and runOutcome are call-local; concurrent workers never share them.
	runStartedAt := s.now()
	runOutcome := telemetry.CollectorRunOutcomeFailTerminal // pessimistic default; overwritten below

	// collector.claimed_run wraps the whole claim-to-ack cycle for every
	// collector family so a trace correlates with the per-collector
	// eshu_dp_workflow_claim_run_duration_seconds metric. The span attributes
	// mirror the metric labels (collector_kind, source_system, outcome). The
	// outcome is set in the End closure so it reflects the final return path.
	var runSpan trace.Span
	if s.Tracer != nil {
		ctx, runSpan = s.Tracer.Start(ctx, telemetry.SpanCollectorClaimedRun)
		runSpan.SetAttributes(
			telemetry.AttrCollectorKind(string(s.CollectorKind)),
			telemetry.AttrSourceSystem(item.SourceSystem),
			telemetry.AttrFairnessKey(item.FairnessKey),
			telemetry.AttrClaimPriority(item.ClaimPriority),
		)
	}

	if s.Tracer != nil && s.CollectorKind == scope.CollectorTerraformState {
		var span trace.Span
		ctx, span = s.Tracer.Start(ctx, telemetry.SpanTerraformStateClaimProcess)
		defer span.End()
	}
	s.recordWorkflowClaimWait(ctx, item)

	defer func() {
		s.recordClaimRunDuration(ctx, item, runStartedAt, runOutcome)
		if runSpan != nil {
			runSpan.SetAttributes(telemetry.AttrOutcome(runOutcome))
			runSpan.End()
		}
	}()

	mutation := s.claimMutation(item, claim)
	if err := s.ControlStore.HeartbeatClaim(ctx, mutation); err != nil {
		return fmt.Errorf("heartbeat claimed %s work item: %w", s.claimedKindLabel(), err)
	}

	dispatchMutation, grantedLease, err := s.grantDispatchLease(ctx, item, claim)
	if err != nil {
		// Track B1 (eshu-hq/eshu#10791): mirror the collect/commit outer
		// budget checks so an exhausted dispatch failure records the
		// terminal outcome instead of fail_retryable.
		if s.attemptBudgetExhausted(item) {
			runOutcome = telemetry.CollectorRunOutcomeFailTerminal
			return s.failTerminalWithSpan(ctx, runSpan, dispatchMutation, item, "collect_failure", FailureClassAttemptBudgetExhausted, budgetExhaustedCause{s.budgetExhaustedError(ctx, item, err)})
		}
		runOutcome = telemetry.CollectorRunOutcomeFailRetryable
		return s.failRetryable(ctx, dispatchMutation, item, "collect_failure", err)
	}
	s.recordClaimDispatchLease(ctx, item, grantedLease)
	item.LeaseExpiresAt = grantedLease

	claimCtx, heartbeatErr, stopHeartbeat := s.startClaimHeartbeat(ctx, dispatchMutation, item, runSpan)
	defer stopHeartbeat()

	collected, ok, err := s.Source.NextClaimed(claimCtx, item)
	if err != nil {
		stopHeartbeat()
		err = attachLeaseLostError(err, heartbeatErr)
		if isTerminalFailure(err) {
			runOutcome = telemetry.CollectorRunOutcomeFailTerminal
			return s.failTerminal(ctx, mutation, item, "collect_failure", "collect_failure", err)
		}
		if s.attemptBudgetExhausted(item) {
			runOutcome = telemetry.CollectorRunOutcomeFailTerminal
			return s.failTerminalWithSpan(ctx, runSpan, mutation, item, "collect_failure", FailureClassAttemptBudgetExhausted, budgetExhaustedCause{s.budgetExhaustedError(ctx, item, err)})
		}
		runOutcome = telemetry.CollectorRunOutcomeFailRetryable
		return s.failRetryable(ctx, mutation, item, "collect_failure", err)
	}
	if !ok {
		stopHeartbeat()
		// Track B1 (eshu-hq/eshu#10791): the release path bypasses the
		// budget checks on the failure paths, so an exhausted item would
		// recycle to pending forever. Terminal it here instead.
		if s.attemptBudgetExhausted(item) {
			runOutcome = telemetry.CollectorRunOutcomeFailTerminal
			return s.failTerminalWithSpan(ctx, runSpan, mutation, item, "collect_failure", FailureClassAttemptBudgetExhausted, budgetExhaustedCause{s.budgetExhaustedError(ctx, item, errNoCollectibleGeneration)})
		}
		if err := s.ControlStore.ReleaseClaim(ctx, mutation); err != nil {
			return fmt.Errorf("release claimed %s work item: %w", s.claimedKindLabel(), err)
		}
		runOutcome = telemetry.CollectorRunOutcomeReleased
		return nil
	}
	if collected.Unchanged {
		var err error
		runOutcome, err = s.completeUnchangedClaim(ctx, claimCtx, runSpan, mutation, item, collected, stopHeartbeat, heartbeatErr)
		return err
	}
	if err := validateClaimedGeneration(item, collected); err != nil {
		stopHeartbeat()
		if cleanupErr := cleanupCollectedFactStream(collected); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		runOutcome = telemetry.CollectorRunOutcomeFailTerminal
		if failErr := s.ControlStore.FailClaimTerminal(ctx, withFailure(mutation, "identity_mismatch", "identity_mismatch", true, err)); failErr != nil {
			return fmt.Errorf("terminal-fail mismatched %s claim: %w", s.claimedKindLabel(), failErr)
		}
		return err
	}
	commitMutation := mutation
	commitMutation.ObservedAt = s.now()
	commitCtx, disposition := WithCommitDisposition(claimCtx)
	if err := s.commitCollected(commitCtx, commitMutation, collected); err != nil {
		stopHeartbeat()
		err = attachLeaseLostError(err, heartbeatErr)
		err = s.recordGenerationDeadLetter(ctx, collected, "commit_failure", err)
		// Mirror the NextClaimed path: a commit-side terminal classification
		// (for example awsruntime stale-fence on CommitAWSScan) must route to
		// FailClaimTerminal so the same orphaned-row loop issue #612 was
		// opened to break cannot resurface through the commit path.
		var failErr error
		runOutcome, failErr = s.recordCommitFailure(ctx, runSpan, mutation, item, err)
		return failErr
	}
	if collected.FreshnessSkipStateWriter != nil && disposition.IsFreshnessSkip() {
		freshnessMutation := mutation
		freshnessMutation.ObservedAt = s.now()
		if err := s.commitClaimedUnchangedState(claimCtx, freshnessMutation, collected, collected.FreshnessSkipStateWriter); err != nil {
			stopHeartbeat()
			err = attachLeaseLostError(err, heartbeatErr)
			var failErr error
			runOutcome, failErr = s.recordCommitFailure(ctx, runSpan, mutation, item, err)
			return failErr
		}
	}
	// #5429: give any source-owned post-commit progress marker (for example
	// ghactionsruntime's cross-cycle run watermark) a chance to advance now
	// that the commit is durable -- never before, never on a failed commit
	// above, and never on a refused one (#10037).
	settledOutcome := s.settleClaimedCommit(ctx, item, collected, disposition)
	completeMutation, err := s.resolvedCompletionMutation(mutation, collected)
	if err != nil {
		runOutcome = telemetry.CollectorRunOutcomeFailTerminal
		if failErr := s.ControlStore.FailClaimTerminal(ctx, withFailure(mutation, "identity_mismatch", "identity_mismatch", true, err)); failErr != nil {
			return fmt.Errorf("terminal-fail mismatched %s claim: %w", s.claimedKindLabel(), failErr)
		}
		return err
	}
	stopHeartbeat()
	if err := drainHeartbeatError(heartbeatErr); err != nil {
		return err
	}
	if err := s.ControlStore.CompleteClaim(ctx, completeMutation); err != nil {
		return fmt.Errorf("complete claimed %s work item: %w", s.claimedKindLabel(), err)
	}
	runOutcome = settledOutcome
	if _, refused := disposition.Refusal(); refused {
		return nil
	}
	if collected.OnCommitted != nil {
		if hookErr := collected.OnCommitted(ctx); hookErr != nil && s.Logger != nil {
			s.Logger.WarnContext(ctx, "claimed collector post-commit hook failed", slog.String("error", hookErr.Error()))
		}
	}
	return s.completeGenerationDeadLetterReplay(ctx, collected)
}

func (s ClaimedService) commitCollected(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	collected CollectedGeneration,
) error {
	if s.Tracer != nil && s.CollectorKind == scope.CollectorTerraformState {
		var span trace.Span
		ctx, span = s.Tracer.Start(ctx, telemetry.SpanTerraformStateFactEmitBatch)
		defer span.End()
	}
	if collected.StateWriter != nil {
		return s.commitCollectedWithState(ctx, mutation, collected)
	}
	if committer, ok := s.Committer.(ClaimedCommitter); ok {
		if collected.FactStreamErr != nil {
			streamCommitter, ok := s.Committer.(StreamErrorClaimedCommitter)
			if !ok {
				if err := cleanupCollectedFactStream(collected); err != nil {
					return err
				}
				return errors.New("claim-aware collector committer must support fact stream errors")
			}
			return streamCommitter.CommitClaimedScopeGenerationWithStreamError(
				ctx,
				mutation,
				collected.Scope,
				collected.Generation,
				collected.Facts,
				collected.FactStreamErr,
			)
		}
		return committer.CommitClaimedScopeGeneration(
			ctx,
			mutation,
			collected.Scope,
			collected.Generation,
			collected.Facts,
		)
	}
	return errors.New("claim-aware collector committer must implement ClaimedCommitter")
}

func cleanupCollectedFactStream(collected CollectedGeneration) error {
	drainFactStream(collected.Facts)
	if collected.FactStreamErr == nil {
		return nil
	}
	if err := collected.FactStreamErr(); err != nil {
		return fmt.Errorf("read fact stream: %w", err)
	}
	return nil
}

// attemptBudgetExhausted reports whether the current claim's work item has
// already consumed its configured retry budget. MaxAttempts == 0 disables the
// guard so legacy callers that have not yet wired a bounded retry policy
// keep their unbounded behavior; the AWS, terraform-state, and scanner
// runners that suffered the runaway loop in issue #612 explicitly set a
// positive budget.
func (s ClaimedService) attemptBudgetExhausted(item workflow.WorkItem) bool {
	return ClaimAttemptBudgetExhausted(s.MaxAttempts, item)
}

func (s ClaimedService) budgetExhaustedError(ctx context.Context, item workflow.WorkItem, cause error) error {
	s.recordAttemptBudgetExhausted(ctx, item)
	return fmt.Errorf(
		"%s work item attempt %d exhausted retry budget %d: %w",
		s.claimedKindLabel(),
		item.AttemptCount,
		s.MaxAttempts,
		cause,
	)
}

func (s ClaimedService) claimedKindLabel() string {
	return string(s.CollectorKind)
}

func (s ClaimedService) now() time.Time {
	if s.Clock != nil {
		return s.Clock().UTC()
	}
	return time.Now().UTC()
}
