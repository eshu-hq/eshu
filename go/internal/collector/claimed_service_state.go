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
