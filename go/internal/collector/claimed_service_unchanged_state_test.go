// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type unchangedStateCommitter struct {
	stateCommitter
	markDisposition func(context.Context)
	unchangedCalls  int
	unchangedErr    error
	unchangedWrote  bool
}

func (c *unchangedStateCommitter) CommitClaimedScopeGeneration(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	factStream <-chan facts.Envelope,
) error {
	if c.markDisposition != nil {
		c.markDisposition(ctx)
	}
	return c.stubClaimedCommitter.CommitClaimedScopeGeneration(ctx, mutation, scopeValue, generation, factStream)
}

func (c *unchangedStateCommitter) CommitClaimedScopeGenerationWithState(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	factStream <-chan facts.Envelope,
	factStreamErr func() error,
	writer GenerationStateWriter,
) error {
	if c.markDisposition != nil {
		for range factStream {
		}
		c.markDisposition(ctx)
		return nil
	}
	return c.stateCommitter.CommitClaimedScopeGenerationWithState(ctx, mutation, scopeValue, generation, factStream, factStreamErr, writer)
}

func (c *unchangedStateCommitter) CommitClaimedUnchangedState(
	ctx context.Context,
	_ workflow.ClaimMutation,
	_ scope.IngestionScope,
	_ scope.ScopeGeneration,
	writer GenerationStateWriter,
) error {
	c.unchangedCalls++
	if c.unchangedErr != nil {
		return c.unchangedErr
	}
	if err := writer(ctx, discardExecutor{}); err != nil {
		return err
	}
	c.unchangedWrote = true
	return nil
}

type nonTerminalCASStubError struct{}

func (nonTerminalCASStubError) Error() string         { return "cursor cas conflict" }
func (nonTerminalCASStubError) TerminalFailure() bool { return false }

type terminalFenceStubError struct{}

func (terminalFenceStubError) Error() string         { return "stale claim fence" }
func (terminalFenceStubError) TerminalFailure() bool { return true }

func TestClaimedServiceUnchangedStatePath(t *testing.T) {
	t.Parallel()

	t.Run("unchanged with StateWriter calls UnchangedStateClaimedCommitter", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		wrote := false
		collected := CollectedGeneration{
			Scope:      testScope(),
			Generation: testGeneration(now),
			Unchanged:  true,
			StateWriter: func(context.Context, CommitExecutor) error {
				wrote = true
				return nil
			},
		}
		committer := &unchangedStateCommitter{}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if committer.unchangedCalls != 1 || !committer.unchangedWrote || !wrote {
			t.Fatalf("unchangedCalls=%d unchangedWrote=%v wrote=%v, want 1/true/true", committer.unchangedCalls, committer.unchangedWrote, wrote)
		}
		if committer.claimedCalls != 0 || committer.stateCalls != 0 {
			t.Fatalf("normal commit calls = (%d, %d), want (0, 0)", committer.claimedCalls, committer.stateCalls)
		}
		if store.completeCalls != 1 {
			t.Fatalf("completeCalls = %d, want 1", store.completeCalls)
		}
	})

	t.Run("unchanged without StateWriter keeps zero-DB-write path", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		collected := CollectedGeneration{
			Scope:      testScope(),
			Generation: testGeneration(now),
			Unchanged:  true,
		}
		committer := &unchangedStateCommitter{}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if committer.unchangedCalls != 0 || committer.claimedCalls != 0 || committer.stateCalls != 0 {
			t.Fatalf("unexpected committer calls: unchanged=%d claimed=%d state=%d", committer.unchangedCalls, committer.claimedCalls, committer.stateCalls)
		}
		if store.completeCalls != 1 {
			t.Fatalf("completeCalls = %d, want 1", store.completeCalls)
		}
	})

	t.Run("unchanged with StateWriter fails retryable when committer lacks interface", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		collected := CollectedGeneration{
			Scope:       testScope(),
			Generation:  testGeneration(now),
			Unchanged:   true,
			StateWriter: func(context.Context, CommitExecutor) error { return nil },
		}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, &stubClaimedCommitter{})

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil (failure recorded on claim)", err)
		}
		if store.completeCalls != 0 || store.retryableFailCalls != 1 {
			t.Fatalf("complete=%d retryableFail=%d, want 0/1", store.completeCalls, store.retryableFailCalls)
		}
		if !strings.Contains(store.lastRetryableFail.FailureClass, "commit_failure") {
			t.Fatalf("FailureClass = %q, want commit_failure", store.lastRetryableFail.FailureClass)
		}
	})

	t.Run("unchanged StateWriter non-terminal CAS conflict fails retryable commit_failure", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		collected := CollectedGeneration{
			Scope:      testScope(),
			Generation: testGeneration(now),
			Unchanged:  true,
			StateWriter: func(context.Context, CommitExecutor) error {
				return nonTerminalCASStubError{}
			},
		}
		committer := &unchangedStateCommitter{}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if store.completeCalls != 0 || store.terminalFailCalls != 0 || store.retryableFailCalls != 1 {
			t.Fatalf("complete=%d terminal=%d retryable=%d, want 0/0/1", store.completeCalls, store.terminalFailCalls, store.retryableFailCalls)
		}
		if store.lastRetryableFail.FailureClass != "commit_failure" {
			t.Fatalf("FailureClass = %q, want commit_failure", store.lastRetryableFail.FailureClass)
		}
	})

	t.Run("unchanged StateWriter terminal fence error fails terminal", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		collected := CollectedGeneration{
			Scope:       testScope(),
			Generation:  testGeneration(now),
			Unchanged:   true,
			StateWriter: func(context.Context, CommitExecutor) error { return nil },
		}
		committer := &unchangedStateCommitter{unchangedErr: terminalFenceStubError{}}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if store.completeCalls != 0 || store.terminalFailCalls != 1 || store.retryableFailCalls != 0 {
			t.Fatalf("complete=%d terminal=%d retryable=%d, want 0/1/0", store.completeCalls, store.terminalFailCalls, store.retryableFailCalls)
		}
	})
}

func TestClaimedServiceFreshnessSkipStateWriter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		mark               func(context.Context)
		wantFreshnessWrite bool
	}{
		{
			name:               "runs on freshness-hint skip",
			mark:               MarkCommitFreshnessSkip,
			wantFreshnessWrite: true,
		},
		{
			name:               "runs on legacy MarkCommitUnchangedSkip",
			mark:               MarkCommitUnchangedSkip,
			wantFreshnessWrite: true,
		},
		{
			name:               "does not run on finalized generation replay",
			mark:               MarkCommitFinalizedReplay,
			wantFreshnessWrite: false,
		},
		{
			name: "does not run on refused commit",
			mark: func(ctx context.Context) {
				MarkCommitRefused(ctx, CommitRefusal{Reason: "destructive_successor_refused"})
			},
			wantFreshnessWrite: false,
		},
		{
			name:               "does not run on normal committed generation",
			mark:               nil,
			wantFreshnessWrite: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
			item := testClaimedWorkItem(now)
			claim := testWorkflowClaim(item.WorkItemID, now)
			store := &stubClaimStore{
				item: item, claim: claim, found: true,
				heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
			}
			freshnessRan := false
			collected := FactsFromSlice(testScope(), testGeneration(now), testFacts(now))
			collected.FreshnessSkipStateWriter = func(context.Context, CommitExecutor) error {
				freshnessRan = true
				return nil
			}
			committer := &unchangedStateCommitter{markDisposition: tc.mark}
			service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

			if err := service.Run(ctx); err != nil {
				t.Fatalf("Run() error = %v, want nil", err)
			}
			if freshnessRan != tc.wantFreshnessWrite {
				t.Fatalf("FreshnessSkipStateWriter ran = %v, want %v", freshnessRan, tc.wantFreshnessWrite)
			}
			wantUnchangedCalls := 0
			if tc.wantFreshnessWrite {
				wantUnchangedCalls = 1
			}
			if committer.unchangedCalls != wantUnchangedCalls {
				t.Fatalf("unchangedCalls = %d, want %d", committer.unchangedCalls, wantUnchangedCalls)
			}
			if store.completeCalls != 1 {
				t.Fatalf("completeCalls = %d, want 1", store.completeCalls)
			}
		})
	}

	t.Run("FreshnessSkipStateWriter error fails claim retryable", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		item := testClaimedWorkItem(now)
		claim := testWorkflowClaim(item.WorkItemID, now)
		store := &stubClaimStore{
			item: item, claim: claim, found: true,
			heartbeat: func(context.Context, workflow.ClaimMutation) error { cancel(); return nil },
		}
		collected := FactsFromSlice(testScope(), testGeneration(now), testFacts(now))
		collected.FreshnessSkipStateWriter = func(context.Context, CommitExecutor) error {
			return errors.New("transient cursor error")
		}
		committer := &unchangedStateCommitter{markDisposition: MarkCommitFreshnessSkip}
		service := testClaimedService(now, claim, scope.CollectorGit, store, &stubClaimedSource{collected: collected, ok: true}, committer)

		if err := service.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if store.completeCalls != 0 || store.retryableFailCalls != 1 {
			t.Fatalf("complete=%d retryable=%d, want 0/1", store.completeCalls, store.retryableFailCalls)
		}
	})
}
