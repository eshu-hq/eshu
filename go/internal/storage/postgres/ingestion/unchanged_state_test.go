// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/claim/fence"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

var _ collector.UnchangedStateClaimedCommitter = IngestionStore{}

func TestIngestionStoreCommitClaimedUnchangedStateInTree(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)

	t.Run("fences via HeartbeatClaim and writes zero facts or generations", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		store := NewIngestionStore(database)
		store.Now = func() time.Time { return now }
		scopeValue, generation, mutation := stateWriterFixture(now)

		writerCalled := false
		err := store.CommitClaimedUnchangedState(ctxBackground(), mutation, scopeValue, generation,
			func(ctx context.Context, exec collector.CommitExecutor) error {
				writerCalled = true
				if database.tx.committed {
					t.Error("state writer ran after commit")
				}
				_, execErr := exec.ExecContext(ctx, "UPDATE collector_scope_cursors SET last_outcome = 'unchanged'")
				return execErr
			},
		)
		if err != nil {
			t.Fatalf("CommitClaimedUnchangedState() error = %v, want nil", err)
		}
		if !writerCalled {
			t.Fatal("state writer did not run")
		}
		if database.beginCalls != 1 || !database.tx.committed || database.tx.rolledBack {
			t.Fatalf("tx state begin=%d committed=%v rolledBack=%v, want 1/true/false", database.beginCalls, database.tx.committed, database.tx.rolledBack)
		}
		sawHeartbeat := false
		sawCursorWrite := false
		for _, exec := range database.tx.execs {
			q := exec.query
			if strings.Contains(q, "workflow_claims") {
				sawHeartbeat = true
			}
			if strings.Contains(q, "collector_scope_cursors") {
				sawCursorWrite = true
			}
			for _, forbidden := range []string{"fact_records", "scope_generations", "fact_work_items", "generation_commit_fences"} {
				if strings.Contains(q, forbidden) {
					t.Fatalf("unchanged state commit unexpectedly wrote %s: %q", forbidden, q)
				}
			}
		}
		if !sawHeartbeat {
			t.Fatal("in-tree unchanged state commit did not execute HeartbeatClaim")
		}
		if !sawCursorWrite {
			t.Fatal("in-tree unchanged state commit did not execute stateWriter")
		}
	})

	t.Run("rolls back when stateWriter fails", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		store := NewIngestionStore(database)
		store.Now = func() time.Time { return now }
		scopeValue, generation, mutation := stateWriterFixture(now)
		boom := errors.New("cursor write failed")

		err := store.CommitClaimedUnchangedState(ctxBackground(), mutation, scopeValue, generation,
			func(context.Context, collector.CommitExecutor) error { return boom },
		)
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want wrapped boom", err)
		}
		if database.tx.committed || !database.tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want false/true", database.tx.committed, database.tx.rolledBack)
		}
	})

	t.Run("fails closed on missing writer or invalid mutation without opening tx", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		store := NewIngestionStore(database)
		scopeValue, generation, mutation := stateWriterFixture(now)

		if err := store.CommitClaimedUnchangedState(ctxBackground(), mutation, scopeValue, generation, nil); err == nil {
			t.Fatal("nil writer returned nil error")
		}
		badMut := mutation
		badMut.WorkItemID = ""
		if err := store.CommitClaimedUnchangedState(ctxBackground(), badMut, scopeValue, generation,
			func(context.Context, collector.CommitExecutor) error { return nil },
		); err == nil {
			t.Fatal("blank work item returned nil error")
		}
		if database.beginCalls != 0 {
			t.Fatalf("beginCalls = %d, want 0", database.beginCalls)
		}
	})
}

func TestIngestionStoreCommitClaimedUnchangedStateSplitClaimPlane(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)

	t.Run("pins, checks deadline, commits state, and never writes generation_commit_fences", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		pinner := &claimFenceFakePinner{}
		store := NewIngestionStore(database)
		store.Now = func() time.Time { return now }
		store.ClaimPlane = &ClaimPlaneFence{
			Pinner:     pinner,
			Code:       claimFenceTestCode,
			PinBackoff: time.Microsecond,
			Ticks:      func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} },
		}

		scopeValue := claimFenceTestScope("scope-unchanged-plane")
		generation := claimFenceTestGeneration("scope-unchanged-plane", "gen-unchanged-plane", now)
		mutation := claimFenceTestMutation("scope-unchanged-plane", "gen-unchanged-plane", "claim-unchanged-plane", 7)

		err := store.CommitClaimedUnchangedState(ctxBackground(), mutation, scopeValue, generation,
			func(ctx context.Context, exec collector.CommitExecutor) error {
				_, execErr := exec.ExecContext(ctx, "UPDATE collector_scope_cursors SET last_outcome = 'unchanged'")
				return execErr
			},
		)
		if err != nil {
			t.Fatalf("CommitClaimedUnchangedState(plane) error = %v, want nil", err)
		}
		if !database.tx.committed || database.tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want true/false", database.tx.committed, database.tx.rolledBack)
		}
		if calls := pinner.snapshot(); len(calls) != 1 {
			t.Fatalf("pin calls = %d, want 1", len(calls))
		}
		for _, exec := range database.tx.execs {
			for _, forbidden := range []string{"workflow_claims", "generation_commit_fences", "scope_generations", "fact_records", "fact_work_items"} {
				if strings.Contains(exec.query, forbidden) {
					t.Fatalf("split claim-plane unchanged state exec unexpectedly touched %s: %q", forbidden, exec.query)
				}
			}
		}
		for _, query := range database.tx.queries {
			for _, forbidden := range []string{"workflow_claims", "generation_commit_fences", "scope_generations"} {
				if strings.Contains(query.query, forbidden) {
					t.Fatalf("split claim-plane unchanged state query unexpectedly touched %s: %q", forbidden, query.query)
				}
			}
		}
	})

	t.Run("failed pin opens zero transactions and skips writer", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		pinner := &claimFenceFakePinner{results: []error{claimFenceCodedError{"stale_fence"}}}
		store := NewIngestionStore(database)
		store.Now = func() time.Time { return now }
		store.ClaimPlane = &ClaimPlaneFence{
			Pinner:     pinner,
			Code:       claimFenceTestCode,
			PinBackoff: time.Microsecond,
		}

		writerCalled := false
		err := store.CommitClaimedUnchangedState(
			ctxBackground(),
			claimFenceTestMutation("scope-s", "gen-s", "claim-s", 2),
			claimFenceTestScope("scope-s"),
			claimFenceTestGeneration("scope-s", "gen-s", now),
			func(context.Context, collector.CommitExecutor) error {
				writerCalled = true
				return nil
			},
		)
		requireRejection(t, err, fence.ReasonStaleFence, true)
		if database.beginCalls != 0 || writerCalled {
			t.Fatalf("beginCalls=%d writerCalled=%v, want 0/false", database.beginCalls, writerCalled)
		}
	})

	t.Run("expired pin deadline rolls back cursor write before commit", func(t *testing.T) {
		t.Parallel()
		clock := now
		database := &fakeTransactionalDB{tx: &fakeTx{}}
		pinner := &claimFenceFakePinner{}
		store := NewIngestionStore(database)
		store.Now = func() time.Time { return clock }
		store.ClaimPlane = &ClaimPlaneFence{
			Pinner:     pinner,
			Code:       claimFenceTestCode,
			PinBackoff: time.Microsecond,
			Ticks:      func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} },
		}

		err := store.CommitClaimedUnchangedState(
			ctxBackground(),
			claimFenceTestMutation("scope-d", "gen-d", "claim-d", 2),
			claimFenceTestScope("scope-d"),
			claimFenceTestGeneration("scope-d", "gen-d", now),
			func(ctx context.Context, exec collector.CommitExecutor) error {
				// Advance clock past the pin deadline margin before checkDeadline runs.
				clock = now.Add(58 * time.Second)
				_, execErr := exec.ExecContext(ctx, "UPDATE collector_scope_cursors SET last_outcome = 'unchanged'")
				return execErr
			},
		)
		requireRejection(t, err, fence.ReasonDeadline, false)
		if database.tx.committed || !database.tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want false/true on deadline rejection", database.tx.committed, database.tx.rolledBack)
		}
	})
}

func TestIngestionStoreCommitClaimedUnchangedStateDispositionSplit(t *testing.T) {
	t.Parallel()

	t.Run("freshness-hint skip marks IsFreshnessSkip true", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{}, queryResponses: []queueFakeRows{{
			rows: [][]any{{"generation-active", "hint-prior", "", "active", false, true}},
		}}}
		scopeValue, generation := successorBackstopFixture("generation-next", false)
		generation.FreshnessHint = "hint-prior"
		ctx, box := collector.WithCommitDisposition(ctxBackground())

		if err := NewIngestionStore(database).CommitScopeGeneration(ctx, scopeValue, generation, testfixtures.FactChannel(nil)); err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v", err)
		}
		if box.Kind() != collector.CommitDispositionUnchangedSkip || !box.IsFreshnessSkip() || box.IsFinalizedReplay() {
			t.Fatalf("box = (kind=%q, freshness=%v, finalized=%v), want (unchanged_skip, true, false)", box.Kind(), box.IsFreshnessSkip(), box.IsFinalizedReplay())
		}
	})

	t.Run("finalized generation replay marks IsFreshnessSkip false and IsFinalizedReplay true", func(t *testing.T) {
		t.Parallel()
		database := &fakeTransactionalDB{tx: &fakeTx{zeroRowExec: upsertScopeGenerationQuery}}
		scopeValue, generation := testRetiringScopeValue(), testRetiringScopeGeneration()
		ctx, box := collector.WithCommitDisposition(ctxBackground())

		if err := NewIngestionStore(database).CommitScopeGeneration(ctx, scopeValue, generation, testfixtures.FactChannel(nil)); err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v", err)
		}
		if box.Kind() != collector.CommitDispositionUnchangedSkip || box.IsFreshnessSkip() || !box.IsFinalizedReplay() {
			t.Fatalf("box = (kind=%q, freshness=%v, finalized=%v), want (unchanged_skip, false, true)", box.Kind(), box.IsFreshnessSkip(), box.IsFinalizedReplay())
		}
	})
}

func ctxBackground() context.Context {
	return context.Background()
}
