// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestMultiBatchInterruptionRecoversToExactGraph(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	runGitTestCmd(t, repoDir, "init")
	runGitTestCmd(t, repoDir, "config", "user.email", "test@eshu.local")
	runGitTestCmd(t, repoDir, "config", "user.name", "Eshu Test")

	writeTestFile(t, repoDir, "go.mod", "module example.com/recover\n\ngo 1.26\n")
	writeTestFile(t, repoDir, "a.go", "package recover\nfunc Root() int { return Step1() }\n")
	writeTestFile(t, repoDir, "b.go", "package recover\nfunc Step1() int { return Step2() }\n")
	writeTestFile(t, repoDir, "c.go", "package recover\nfunc Step2() int { return Step3() }\n")
	writeTestFile(t, repoDir, "d.go", "package recover\nfunc Step3() int { return Step4() }\n")
	writeTestFile(t, repoDir, "e.go", "package recover\nfunc Step4() int { return 42 }\n")
	runGitTestCmd(t, repoDir, "add", ".")
	runGitTestCmd(t, repoDir, "commit", "-m", "initial chain")

	// Reference clean build for exact expected node and edge totals.
	refStore, err := Open(ctx, filepath.Join(t.TempDir(), "ref.sqlite"), WithWorktreeRoot(repoDir))
	if err != nil {
		t.Fatalf("Open(ref): %v", err)
	}
	t.Cleanup(func() { _ = refStore.Close() })
	refStats, err := refStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("ref IndexWorktree: %v", err)
	}
	if refStats.NodesTotal != 5 || refStats.EdgesTotal != 4 {
		t.Fatalf("unexpected reference totals: nodes=%d edges=%d", refStats.NodesTotal, refStats.EdgesTotal)
	}

	origBatchSize := parseBatchSize
	origParseHook := testBeforeParseFileHook
	origFinalizeHook := testBeforeFinalizeBatchHook
	t.Cleanup(func() {
		parseBatchSize = origBatchSize
		testBeforeParseFileHook = origParseHook
		testBeforeFinalizeBatchHook = origFinalizeHook
	})
	parseBatchSize = 2

	// Case 1: Interruption mid-batches (batch 1 commits, batch 2 cancels).
	t.Run("mid_batch_cancel", func(t *testing.T) {
		store, err := Open(ctx, filepath.Join(t.TempDir(), "mid.sqlite"), WithWorktreeRoot(repoDir))
		if err != nil {
			t.Fatalf("Open(mid): %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })

		cancelCtx, cancel := context.WithCancel(ctx)
		seen := 0
		testBeforeParseFileHook = func(string) {
			seen++
			if seen == 3 {
				cancel()
			}
		}
		testBeforeFinalizeBatchHook = nil

		if _, err := store.IndexWorktree(cancelCtx, IndexOptions{WorktreeRoot: repoDir, Workers: 1}); err == nil {
			t.Fatal("expected canceled mid-batch IndexWorktree to return an error")
		}
		testBeforeParseFileHook = nil

		// worktree_in_progress must remain set while multi-batch indexing is incomplete.
		wid := testWorktreeID(store)
		inProgress, err := store.isWorktreeIndexInProgress(ctx, wid)
		if err != nil {
			t.Fatalf("isWorktreeIndexInProgress after mid-batch cancel: %v", err)
		}
		if !inProgress {
			t.Fatal("expected worktree_in_progress=true after mid-batch cancel")
		}

		// Subsequent non-Full IndexWorktree must recover exact node and edge counts.
		recStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Workers: 1})
		if err != nil {
			t.Fatalf("recovery IndexWorktree: %v", err)
		}
		if recStats.NodesTotal != refStats.NodesTotal || recStats.EdgesTotal != refStats.EdgesTotal {
			t.Fatalf("mid-batch recovery mismatch: got (%d nodes, %d edges), want (%d, %d)",
				recStats.NodesTotal, recStats.EdgesTotal, refStats.NodesTotal, refStats.EdgesTotal)
		}
		inProgressAfter, err := store.isWorktreeIndexInProgress(ctx, wid)
		if err != nil || inProgressAfter {
			t.Fatalf("isWorktreeIndexInProgress after recovery = (%v, %v), want false", inProgressAfter, err)
		}
	})

	// Case 2: Interruption after ALL file batches commit, right before finalize tx.
	t.Run("before_finalize_failure", func(t *testing.T) {
		store, err := Open(ctx, filepath.Join(t.TempDir(), "prefinal.sqlite"), WithWorktreeRoot(repoDir))
		if err != nil {
			t.Fatalf("Open(prefinal): %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })

		testBeforeParseFileHook = nil
		testBeforeFinalizeBatchHook = func() error {
			return errors.New("simulated crash before finalize tx")
		}

		if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Workers: 1}); err == nil {
			t.Fatal("expected pre-finalize IndexWorktree failure")
		}
		testBeforeFinalizeBatchHook = nil

		// Every file already has matching disk hash, yet edges=0: in_progress MUST stay set!
		wid := testWorktreeID(store)
		inProgress, err := store.isWorktreeIndexInProgress(ctx, wid)
		if err != nil {
			t.Fatalf("isWorktreeIndexInProgress before finalize: %v", err)
		}
		if !inProgress {
			t.Fatal("expected worktree_in_progress=true with 0 finalized edges")
		}

		// Non-Full retry must NOT take the unchanged fast path; it must restore all edges.
		recStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Workers: 1})
		if err != nil {
			t.Fatalf("pre-finalize recovery IndexWorktree: %v", err)
		}
		if recStats.NodesTotal != refStats.NodesTotal || recStats.EdgesTotal != refStats.EdgesTotal {
			t.Fatalf("pre-finalize recovery mismatch: got (%d nodes, %d edges), want (%d, %d)",
				recStats.NodesTotal, recStats.EdgesTotal, refStats.NodesTotal, refStats.EdgesTotal)
		}
		inProgressAfter, err := store.isWorktreeIndexInProgress(ctx, wid)
		if err != nil || inProgressAfter {
			t.Fatalf("isWorktreeIndexInProgress after pre-finalize recovery = (%v, %v), want false", inProgressAfter, err)
		}
	})
}
