// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// CommitExecutor aliases the Layer 0 commit transaction executor port.
type CommitExecutor = collectorcontract.CommitExecutor

// GenerationStateWriter aliases the Layer 0 commit-transaction state writer.
type GenerationStateWriter = collectorcontract.GenerationStateWriter

// StateClaimedCommitter persists a claimed generation together with
// collector-owned state in one transaction. A collector that sets
// CollectedGeneration.StateWriter needs a committer that implements it.
type StateClaimedCommitter interface {
	CommitClaimedScopeGenerationWithState(
		context.Context,
		workflow.ClaimMutation,
		scope.IngestionScope,
		scope.ScopeGeneration,
		<-chan facts.Envelope,
		func() error,
		GenerationStateWriter,
	) error
}

// UnchangedStateClaimedCommitter persists collector-owned state for a claimed
// generation whose content did not change (either an explicit Unchanged result
// or a freshness-hint skip).
type UnchangedStateClaimedCommitter interface {
	CommitClaimedUnchangedState(
		context.Context,
		workflow.ClaimMutation,
		scope.IngestionScope,
		scope.ScopeGeneration,
		GenerationStateWriter,
	) error
}
