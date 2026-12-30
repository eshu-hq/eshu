// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// grantDispatchLease performs a dispatch-time heartbeat and returns its
// mutation plus the exact lease the store just granted
// (ObservedAt + LeaseDuration). The claimed item can carry a lease granted
// minutes earlier while the claim waited; the extension satellite fails
// closed on a past deadline (eshu-hq/eshu#9205), so the caller must ship the
// returned lease to the satellite instead of the frozen claim-time snapshot.
// A heartbeat error means the grant is lost or fenced away: the caller must
// fail the claim instead of dispatching into certain expiry. Fencing stays
// enforced by the store, which rejects a heartbeat whose claim ID, fencing
// token, or owner no longer holds the item.
func (s ClaimedService) grantDispatchLease(
	ctx context.Context,
	item workflow.WorkItem,
	claim workflow.Claim,
) (workflow.ClaimMutation, time.Time, error) {
	mutation := s.claimMutation(item, claim)
	if err := s.ControlStore.HeartbeatClaim(ctx, mutation); err != nil {
		return mutation, time.Time{}, fmt.Errorf("dispatch heartbeat claimed %s work item: %w", s.claimedKindLabel(), err)
	}
	granted := mutation.ObservedAt.Add(mutation.LeaseDuration)
	if !granted.After(s.now()) {
		// If the dispatch heartbeat round-trip outlived its own lease TTL
		// under burst load, refresh once before launching so a live claim does
		// not fail closed inside the extension host with an expired deadline.
		mutation = s.claimMutation(item, claim)
		if err := s.ControlStore.HeartbeatClaim(ctx, mutation); err != nil {
			return mutation, time.Time{}, fmt.Errorf("dispatch heartbeat claimed %s work item: %w", s.claimedKindLabel(), err)
		}
		granted = mutation.ObservedAt.Add(mutation.LeaseDuration)
	}
	return mutation, granted, nil
}

// startClaimHeartbeat starts the background heartbeat loop and derives a
// claim context canceled with ErrClaimLeaseLost if renewal fails (#12854).
// The returned stop function stops the loop, waits for its goroutine to exit,
// and releases the derived claim context.
func (s ClaimedService) startClaimHeartbeat(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	runSpan trace.Span,
) (context.Context, <-chan error, func()) {
	heartbeatCtx, stopHeartbeatCtx := context.WithCancel(ctx)
	claimCtx, cancelClaim := context.WithCancelCause(ctx)
	heartbeatErr, waitHeartbeat := s.startHeartbeatLoop(heartbeatCtx, mutation, item, runSpan, cancelClaim)
	stop := func() {
		stopHeartbeatCtx()
		waitHeartbeat()
		cancelClaim(nil)
	}
	return claimCtx, heartbeatErr, stop
}

func attachLeaseLostError(err error, heartbeatErr <-chan error) error {
	if hbErr := drainHeartbeatError(heartbeatErr); hbErr != nil && !errors.Is(err, ErrClaimLeaseLost) {
		return fmt.Errorf("%w: %w", hbErr, err)
	}
	return err
}

// startHeartbeatLoop renews the claimed lease in the background on every
// HeartbeatInterval tick while enforcing a local lease-expiry watchdog
// (#12854). Each HeartbeatClaim RPC is bounded to min(remaining,
// HeartbeatInterval) so a hung store connection cannot outlive the local lease
// deadline. Fenced rejections (workflow.ErrClaimRejected) cancel claimCtx
// immediately with ErrClaimLeaseLost (outcome="fenced"). Transient non-fenced
// errors while the local lease deadline is still in the future log a bounded
// WARN and retry on subsequent ticks; once the local lease deadline elapses
// without a successful renewal, claimCtx is canceled with ErrClaimLeaseLost
// (outcome="heartbeat_error"). Clean cancellation of ctx (claim finished or
// service shutdown) exits without reporting lease loss. The returned wait
// function blocks until the goroutine exits so callers drain the error channel
// and end spans without racing.
func (s ClaimedService) startHeartbeatLoop(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	runSpan trace.Span,
	cancelClaim context.CancelCauseFunc,
) (<-chan error, func()) {
	errc := make(chan error, 1)
	done := make(chan struct{})
	claimStart := s.now()
	leaseDeadline := item.LeaseExpiresAt
	if leaseDeadline.IsZero() {
		leaseDeadline = claimStart.Add(s.ClaimLeaseTTL)
	}

	failLeaseLost := func(now time.Time, fenced bool, cause error) {
		leaseAge := max(now.Sub(claimStart).Seconds(), 0)
		s.recordClaimLeaseLost(ctx, runSpan, item, leaseAge, fenced)
		hbErr := fmt.Errorf("%w: heartbeat claimed %s work item: %w", ErrClaimLeaseLost, s.claimedKindLabel(), cause)
		errc <- hbErr
		if cancelClaim != nil {
			cancelClaim(hbErr)
		}
	}

	go func() {
		defer close(done)
		ticker := time.NewTicker(s.HeartbeatInterval)
		defer ticker.Stop()

		leaseTimer := time.NewTimer(max(leaseDeadline.Sub(claimStart), 0))
		defer leaseTimer.Stop()

		var lastErr error
		for {
			select {
			case <-ctx.Done():
				return
			case <-leaseTimer.C:
				if ctx.Err() != nil {
					return
				}
				failLeaseLost(s.now(), false, leaseExpiryCause(lastErr))
				return
			case <-ticker.C:
				select {
				case <-ctx.Done():
					return
				case <-leaseTimer.C:
					if ctx.Err() != nil {
						return
					}
					failLeaseLost(s.now(), false, leaseExpiryCause(lastErr))
					return
				default:
				}

				now := s.now()
				remaining := leaseDeadline.Sub(now)
				if remaining <= 0 {
					failLeaseLost(now, false, leaseExpiryCause(lastErr))
					return
				}
				callCtx, callCancel := context.WithTimeout(ctx, min(remaining, s.HeartbeatInterval))
				next := mutation
				next.ObservedAt = now
				err := s.ControlStore.HeartbeatClaim(callCtx, next)
				callCancel()

				if err != nil {
					if ctx.Err() != nil {
						return
					}
					if errors.Is(err, workflow.ErrClaimRejected) {
						failLeaseLost(s.now(), true, err)
						return
					}
					afterErr := s.now()
					if !afterErr.Before(leaseDeadline) {
						failLeaseLost(afterErr, false, err)
						return
					}
					select {
					case <-leaseTimer.C:
						if ctx.Err() != nil {
							return
						}
						failLeaseLost(afterErr, false, err)
						return
					default:
					}
					lastErr = err
					s.recordClaimHeartbeatTransientFailure(
						ctx,
						item,
						leaseDeadline.Sub(afterErr).Seconds(),
						errors.Is(err, context.DeadlineExceeded),
					)
					continue
				}

				lastErr = nil
				leaseTTL := next.LeaseDuration
				if leaseTTL <= 0 {
					leaseTTL = s.ClaimLeaseTTL
				}
				leaseDeadline = next.ObservedAt.Add(leaseTTL)
				leaseTimer.Reset(max(leaseDeadline.Sub(s.now()), 0))
				s.recordClaimLeaseAge(ctx, item, next.ObservedAt.Sub(claimStart).Seconds())
			}
		}
	}()
	return errc, func() { <-done }
}

func leaseExpiryCause(lastErr error) error {
	if lastErr != nil {
		return lastErr
	}
	return context.DeadlineExceeded
}

// commitCollectedWithState commits a generation that carries collector-owned
// state. The state must commit with the generation, so a committer that cannot
// persist it fails the claim instead of committing the facts alone: a
// generation committed without its state would read as fully collected.
func (s ClaimedService) commitCollectedWithState(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	collected CollectedGeneration,
) error {
	committer, ok := s.Committer.(StateClaimedCommitter)
	if !ok {
		if err := cleanupCollectedFactStream(collected); err != nil {
			return err
		}
		return errors.New("claim-aware collector committer must support generation state")
	}
	if err := committer.CommitClaimedScopeGenerationWithState(
		ctx,
		mutation,
		collected.Scope,
		collected.Generation,
		collected.Facts,
		collected.FactStreamErr,
		collected.StateWriter,
	); err != nil {
		return fmt.Errorf("commit claimed generation with state: %w", err)
	}
	return nil
}

// commitClaimedUnchangedState persists collector-owned state under the active
// claim fence without writing fact_records, scope_generations, or projector
// work items. Used when a source reports Unchanged with StateWriter, or when a
// normal commit is short-circuited by a freshness-hint skip with
// FreshnessSkipStateWriter.
func (s ClaimedService) commitClaimedUnchangedState(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	collected CollectedGeneration,
	writer GenerationStateWriter,
) error {
	committer, ok := s.Committer.(UnchangedStateClaimedCommitter)
	if !ok {
		return errors.New("claim-aware collector committer must support unchanged generation state")
	}
	if err := committer.CommitClaimedUnchangedState(
		ctx,
		mutation,
		collected.Scope,
		collected.Generation,
		writer,
	); err != nil {
		return fmt.Errorf("commit claimed unchanged state: %w", err)
	}
	return nil
}

func (s ClaimedService) completeUnchangedClaim(
	ctx context.Context,
	claimCtx context.Context,
	runSpan trace.Span,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	collected CollectedGeneration,
	stopHeartbeat func(),
	heartbeatErr <-chan error,
) (string, error) {
	completeMutation, err := s.resolvedCompletionMutation(mutation, collected)
	if err != nil {
		if failErr := s.ControlStore.FailClaimTerminal(ctx, withFailure(mutation, "identity_mismatch", "identity_mismatch", true, err)); failErr != nil {
			return telemetry.CollectorRunOutcomeFailTerminal, fmt.Errorf("terminal-fail mismatched %s claim: %w", s.claimedKindLabel(), failErr)
		}
		return telemetry.CollectorRunOutcomeFailTerminal, err
	}
	if collected.StateWriter != nil {
		unchangedMutation := mutation
		unchangedMutation.ObservedAt = s.now()
		if err := s.commitClaimedUnchangedState(claimCtx, unchangedMutation, collected, collected.StateWriter); err != nil {
			stopHeartbeat()
			err = attachLeaseLostError(err, heartbeatErr)
			return s.recordCommitFailure(ctx, runSpan, mutation, item, err)
		}
	}
	// #9420: an unchanged generation has nothing to commit. The hook fires
	// after the resolution check and before the heartbeat drain and
	// CompleteClaim, the same position relative to claim completion as on the
	// commit path; a lost lease or a failed CompleteClaim therefore leaves the
	// row written and a re-run rewrites it.
	s.observeClaimedGenerationCommitted(ctx, item)
	stopHeartbeat()
	if err := drainHeartbeatError(heartbeatErr); err != nil {
		return telemetry.CollectorRunOutcomeFailTerminal, err
	}
	if err := s.ControlStore.CompleteClaim(ctx, completeMutation); err != nil {
		return telemetry.CollectorRunOutcomeFailTerminal, fmt.Errorf("complete unchanged claimed %s work item: %w", s.claimedKindLabel(), err)
	}
	return telemetry.CollectorRunOutcomeUnchanged, s.completeGenerationDeadLetterReplay(ctx, collected)
}

func (s ClaimedService) recordCommitFailure(
	ctx context.Context,
	runSpan trace.Span,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	err error,
) (string, error) {
	if isTerminalFailure(err) {
		return telemetry.CollectorRunOutcomeFailTerminal, s.failTerminal(ctx, mutation, item, "commit_failure", "commit_failure", err)
	}
	if s.attemptBudgetExhausted(item) {
		return telemetry.CollectorRunOutcomeFailTerminal, s.failTerminalWithSpan(ctx, runSpan, mutation, item, "commit_failure", FailureClassAttemptBudgetExhausted, budgetExhaustedCause{s.budgetExhaustedError(ctx, item, err)})
	}
	return telemetry.CollectorRunOutcomeFailRetryable, s.failRetryable(ctx, mutation, item, "commit_failure", err)
}

// ClaimedGenerationCommitObserver is an optional post-commit hook a
// claim-aware ClaimedSource may implement to durably record source-owned
// progress state (for example ghactionsruntime's cross-cycle run watermark,
// issue #5429) only AFTER ClaimedService has durably committed the claimed
// generation's facts. See processClaimed in claimed_service.go for the call
// sites: it fires exactly once, immediately after commitCollected succeeds,
// before the claim itself is completed. A commit the committer refused returned
// nil too, but stored nothing, so it fires ClaimedGenerationRefusalObserver
// instead (#10037). An unchanged generation has no fact
// commit; ClaimedService fires the hook once that generation's completion
// mutation resolves, before the claim completes, so an unchanged result
// records progress exactly like a committed one (#9420).
//
// This ordering exists because NextClaimed only PRODUCES a generation;
// ClaimedService commits it afterward (commitCollected), and that commit can
// still fail and route the claim to a retry. A source that durably advances
// its own progress marker inside NextClaimed -- before the commit describing
// that marker is known to have succeeded -- can advance the marker even when
// the commit it was meant to describe never lands. On a later retry of the
// SAME work item, the source then compares its freshly fetched window
// against an ALREADY-ADVANCED marker and silently stops re-detecting the
// very gap the marker exists to catch. Issue #5429 was exactly this:
// ghactionsruntime saved its run watermark inside NextClaimed, ahead of the
// fact commit it was supposed to describe, so a commit failure followed by a
// retry made the watermark's own gap detection go silently blind on the
// retry.
//
// Absence is safe: a ClaimedSource that does not implement this interface is
// unaffected -- ClaimedService type-asserts optionally and calls nothing,
// mirroring GenerationDeadLetterReplayCompleter's optionality
// (claimed_service_failures.go). The assertion is on s.Source itself, so a
// wrapping Source hides the hook unless it forwards it, and then nothing reports
// the absence (#10063).
type ClaimedGenerationCommitObserver interface {
	// ObserveClaimedGenerationCommitted is called once per successfully
	// committed (or unchanged-resolved) claim cycle, after the durable
	// commit and before claim completion. item is the SAME workflow.WorkItem NextClaimed received
	// for this cycle, so an implementation can look up whatever per-item
	// state it stashed during NextClaimed (see
	// ghactionsruntime.pendingWatermarks for the reference implementation).
	//
	// An error here MUST be treated as non-fatal by the caller: the facts
	// already committed durably, so there is nothing to roll back -- it
	// means only that the source's own progress marker did not advance this
	// cycle. That is safe by construction: the marker simply stays where it
	// was, so the source's next successful commit (for this or a later
	// generation of the same scope) re-evaluates against the same
	// not-yet-advanced marker and still catches any gap that would
	// otherwise have gone undetected. ClaimedService therefore records the
	// error as a span event and a counter and continues completing the claim; it does
	// NOT fail the claim and does NOT roll back the already-committed
	// facts.
	ObserveClaimedGenerationCommitted(ctx context.Context, item workflow.WorkItem) error
}

// ClaimedGenerationRefusalObserver is the optional hook a claim-aware
// ClaimedSource implements to hear that its generation was refused (#10037).
// A refusal returns a nil commit error, so the claim completes, but no facts
// landed: the source must not advance a progress marker or report a success.
// ClaimedService therefore calls this hook in place of
// ClaimedGenerationCommitObserver, never alongside it, at the same point in
// the cycle. A source that implements only the commit observer hears nothing
// on a refusal, and its marker holds.
type ClaimedGenerationRefusalObserver interface {
	// ObserveClaimedGenerationRefused is called once per refused commit, after
	// the rollback and before claim completion. item is the SAME
	// workflow.WorkItem NextClaimed received. An error is non-fatal for the
	// same reason a commit observer error is: nothing landed to roll back, and
	// the next tick recollects.
	ObserveClaimedGenerationRefused(ctx context.Context, item workflow.WorkItem, refusal CommitRefusal) error
}

// observeClaimedGenerationCommitted invokes the optional
// ClaimedGenerationCommitObserver hook for s.Source, if it implements one.
// Called from settleClaimedCommit after a commit that was not refused, and
// after an unchanged generation's completion mutation resolves (#9420). A
// hook error is recorded as a span event on the current claimed-run span,
// counted on eshu_dp_workflow_claim_commit_observer_failures_total, and
// swallowed -- see ClaimedGenerationCommitObserver's doc comment for why
// that is safe rather than a silent failure: the fact commit already
// happened, and the marker that didn't advance is self-healing on the
// source's next successful commit.
func (s ClaimedService) observeClaimedGenerationCommitted(ctx context.Context, item workflow.WorkItem) {
	observer, ok := s.Source.(ClaimedGenerationCommitObserver)
	if !ok {
		return
	}
	if err := observer.ObserveClaimedGenerationCommitted(ctx, item); err != nil {
		s.recordObserverFailure(ctx, item, "claimed_generation_commit_observer_failed", err)
	}
}

// observeClaimedGenerationRefused invokes the optional
// ClaimedGenerationRefusalObserver hook for s.Source, if it implements one. A
// hook error takes the same non-fatal path as a commit observer error.
func (s ClaimedService) observeClaimedGenerationRefused(ctx context.Context, item workflow.WorkItem, refusal CommitRefusal) {
	observer, ok := s.Source.(ClaimedGenerationRefusalObserver)
	if !ok {
		return
	}
	if err := observer.ObserveClaimedGenerationRefused(ctx, item, refusal); err != nil {
		s.recordObserverFailure(ctx, item, "claimed_generation_refusal_observer_failed", err)
	}
}

// settleClaimedCommit runs what follows a commit that returned nil and returns
// the claim's run outcome. A refused generation stored nothing (#10037), so it
// reaches only the refusal observer, records no fact volume, and reads as
// outcome refused; every other disposition keeps the committed path. The claim
// completes either way, and the next tick recollects.
func (s ClaimedService) settleClaimedCommit(
	ctx context.Context,
	item workflow.WorkItem,
	collected CollectedGeneration,
	disposition *CommitDisposition,
) string {
	if refusal, refused := disposition.Refusal(); refused {
		s.observeClaimedGenerationRefused(ctx, item, refusal)
		return telemetry.CollectorRunOutcomeRefused
	}
	if disposition.Kind() == CommitDispositionUnchangedSkip &&
		item.CollectorKind == scope.CollectorSecurityAlert &&
		shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
		slog.InfoContext(ctx, "security_alert.scope_retirement_unchanged_skipped",
			slog.String("collector_instance_id", item.CollectorInstanceID),
			slog.String("scope_id", item.ScopeID),
			slog.String("generation_id", item.GenerationID),
		)
	}
	s.observeClaimedGenerationCommitted(ctx, item)
	s.recordClaimFactsEmitted(ctx, item, collected)
	return telemetry.CollectorRunOutcomeSuccess
}

// recordObserverFailure reports a swallowed observer error as a span event and
// on eshu_dp_workflow_claim_commit_observer_failures_total.
func (s ClaimedService) recordObserverFailure(ctx context.Context, item workflow.WorkItem, event string, err error) {
	if s.Instruments != nil && s.Instruments.WorkflowClaimCommitObserverFailures != nil {
		s.Instruments.WorkflowClaimCommitObserverFailures.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrCollectorKind(string(s.CollectorKind)),
			telemetry.AttrSourceSystem(item.SourceSystem),
		))
	}
	trace.SpanFromContext(ctx).AddEvent(
		event,
		trace.WithAttributes(
			telemetry.AttrCollectorKind(string(s.CollectorKind)),
			telemetry.AttrSourceSystem(item.SourceSystem),
			attribute.String("error", err.Error()),
		),
	)
}
