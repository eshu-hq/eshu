// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// CommitClaimedUnchangedState verifies the active workflow claim fence and
// executes stateWriter in a short transaction without writing fact_records,
// scope_generations, or projector work items.
//
// On the in-tree path (s.ClaimPlane == nil), it fences via HeartbeatClaim on
// the open transaction. On the split claim-plane path (s.ClaimPlane != nil),
// it calls beginClaimFence before opening the transaction, checkDeadline before
// committing, and afterCommit/finish around completion; it intentionally omits
// claimFence.writeFence because generation_commit_fences references
// scope_generations(generation_id) and unchanged commits write zero
// scope_generations rows.
func (s IngestionStore) CommitClaimedUnchangedState(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	stateWriter collector.GenerationStateWriter,
) (retErr error) {
	if stateWriter == nil {
		return errors.New("generation state writer is required")
	}
	if err := pgshared.ValidateClaimMutation(mutation); err != nil {
		return err
	}
	if strings.TrimSpace(scopeValue.ScopeID) == "" {
		return errors.New("scope_id is required")
	}
	if strings.TrimSpace(generation.ScopeID) != "" && generation.ScopeID != scopeValue.ScopeID {
		return fmt.Errorf("generation scope_id %q does not match scope_id %q", generation.ScopeID, scopeValue.ScopeID)
	}
	if s.beginner == nil {
		return errors.New("transaction beginner is required")
	}

	var claimFence *claimFenceSession
	if s.ClaimPlane != nil {
		var err error
		if ctx, claimFence, err = s.beginClaimFence(ctx, mutation, scopeValue, generation.GenerationID); err != nil {
			return err
		}
		defer func() { retErr = claimFence.finish(ctx, generation.GenerationID, retErr) }()
	}

	stageStart := time.Now()
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin unchanged state transaction: %w", err)
	}
	s.logCommitStage(ctx, scopeValue, generation, "begin_unchanged_state_transaction", stageStart)

	transactionClosed := false
	defer func() {
		if !transactionClosed {
			_ = tx.Rollback()
		}
	}()

	switch {
	case s.ClaimPlane == nil:
		mutation.ObservedAt = s.now()
		controlStore := workflowcontrol.NewWorkflowControlStore(tx)
		if err := controlStore.HeartbeatClaim(ctx, mutation); err != nil {
			return fmt.Errorf("verify active workflow claim before unchanged state commit: %w", err)
		}
	case claimFence == nil:
		return errors.New("claim-plane commit fence: claim plane is configured but no fence session is active")
	}

	stageStart = time.Now()
	if err := writeGenerationState(ctx, tx, stateWriter); err != nil {
		return err
	}
	s.logCommitStage(ctx, scopeValue, generation, "write_unchanged_generation_state", stageStart)

	if claimFence != nil {
		if err := claimFence.checkDeadline(ctx, generation.GenerationID); err != nil {
			return err
		}
	}

	stageStart = time.Now()
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit unchanged state transaction: %w", err)
	}
	transactionClosed = true
	if claimFence != nil {
		ctx = claimFence.afterCommit()
	}
	s.logCommitStage(ctx, scopeValue, generation, "commit_unchanged_state", stageStart)
	return nil
}
