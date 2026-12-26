// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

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
