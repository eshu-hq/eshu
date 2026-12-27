// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

type refusingBootstrapCommitter struct {
	refuse bool
}

func (c refusingBootstrapCommitter) CommitScopeGeneration(
	ctx context.Context,
	_ scope.IngestionScope,
	_ scope.ScopeGeneration,
	_ <-chan facts.Envelope,
) error {
	if c.refuse {
		collector.MarkCommitRefused(ctx, collector.CommitRefusal{Reason: "baseline_mismatch"})
	}
	return nil
}

func TestBootstrapCommitInvokesOnCommittedUnlessRefused(t *testing.T) {
	t.Parallel()

	closedFacts := func() <-chan facts.Envelope {
		ch := make(chan facts.Envelope)
		close(ch)
		return ch
	}

	var committedCalls atomic.Int32
	state := &collectorDrainState{
		committer:       refusingBootstrapCommitter{refuse: false},
		collectionStart: time.Now(),
	}
	if err := state.commitCollectedGeneration(
		context.Background(),
		collector.CollectedGeneration{
			Scope:      scope.IngestionScope{ScopeID: "scope-ok"},
			Generation: scope.ScopeGeneration{GenerationID: "gen-ok"},
			Facts:      closedFacts(),
			OnCommitted: func(context.Context) error {
				committedCalls.Add(1)
				return nil
			},
		},
		nil,
		time.Now(),
	); err != nil {
		t.Fatalf("commitCollectedGeneration(ok) error = %v", err)
	}
	if got := committedCalls.Load(); got != 1 {
		t.Fatalf("OnCommitted calls on commit = %d, want 1", got)
	}

	var refusedCalls atomic.Int32
	refusedState := &collectorDrainState{
		committer:       refusingBootstrapCommitter{refuse: true},
		collectionStart: time.Now(),
	}
	if err := refusedState.commitCollectedGeneration(
		context.Background(),
		collector.CollectedGeneration{
			Scope:      scope.IngestionScope{ScopeID: "scope-refused"},
			Generation: scope.ScopeGeneration{GenerationID: "gen-refused"},
			Facts:      closedFacts(),
			OnCommitted: func(context.Context) error {
				refusedCalls.Add(1)
				return nil
			},
		},
		nil,
		time.Now(),
	); err != nil {
		t.Fatalf("commitCollectedGeneration(refused) error = %v", err)
	}
	if got := refusedCalls.Load(); got != 0 {
		t.Fatalf("OnCommitted calls on refusal = %d, want 0", got)
	}
}
