// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

// TestEvaluateDeadCodeSnapshotIsolatedFromConcurrentWrite proves that all
// snapshot reads inside Store.EvaluateDeadCode execute in a single read-only
// SQLite WAL transaction, both under a deterministic write-between-reads hook
// and under concurrent EvaluateDeadCode readers sharing the reader pool
// against an active WAL writer.
func TestEvaluateDeadCodeSnapshotIsolatedFromConcurrentWrite(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod":  "module example.com/tornread\n\ngo 1.24\n",
		"main.go": "package main\n\nfunc deadHelper() {}\nfunc main() {}\n",
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	wid := testWorktreeID(store)

	t.Run("hook_between_files_and_coverage", func(t *testing.T) {
		var hookErr error
		snap, err := store.loadDeadCodeSnapshotWithHook(ctx, wid, func() {
			tx, txErr := store.writer.BeginTx(ctx, nil)
			if txErr != nil {
				hookErr = txErr
				return
			}
			if _, execErr := tx.ExecContext(ctx, `UPDATE files SET content_hash = 'hash-after-files-read' WHERE worktree_id = ? AND path = 'main.go'`, wid); execErr != nil {
				_ = tx.Rollback()
				hookErr = execErr
				return
			}
			if _, execErr := tx.ExecContext(ctx, `UPDATE file_exactness SET content_hash = 'hash-after-files-read' WHERE worktree_id = ? AND path = 'main.go'`, wid); execErr != nil {
				_ = tx.Rollback()
				hookErr = execErr
				return
			}
			hookErr = tx.Commit()
		})
		if err != nil {
			t.Fatalf("loadDeadCodeSnapshotWithHook: %v", err)
		}
		if hookErr != nil {
			t.Fatalf("concurrent writer hook failed: %v", hookErr)
		}
		report := exactdeadcode.Evaluate(snap, exactdeadcode.Options{})
		if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
			t.Fatalf("torn snapshot read degraded exactness: truth=%+v blockers=%+v", report.Truth, report.Analysis.ObservedBlockers)
		}
	})

	t.Run("concurrent_evaluators_with_active_writer", func(t *testing.T) {
		var stopWriter atomic.Bool
		var writerErr error
		var writerWG sync.WaitGroup
		writerWG.Add(1)
		go func() {
			defer writerWG.Done()
			for i := 0; !stopWriter.Load() && i < 200; i++ {
				nextHash := fmt.Sprintf("concurrent-hash-%d", i)
				tx, txErr := store.writer.BeginTx(ctx, nil)
				if txErr != nil {
					writerErr = txErr
					return
				}
				if _, execErr := tx.ExecContext(ctx, `UPDATE files SET content_hash = ? WHERE worktree_id = ? AND path = 'main.go'`, nextHash, wid); execErr != nil {
					_ = tx.Rollback()
					writerErr = execErr
					return
				}
				if _, execErr := tx.ExecContext(ctx, `UPDATE file_exactness SET content_hash = ? WHERE worktree_id = ? AND path = 'main.go'`, nextHash, wid); execErr != nil {
					_ = tx.Rollback()
					writerErr = execErr
					return
				}
				if commitErr := tx.Commit(); commitErr != nil {
					writerErr = commitErr
					return
				}
			}
		}()

		const readerWorkers = 4
		const itersPerWorker = 15
		errCh := make(chan error, readerWorkers*itersPerWorker)
		var readerWG sync.WaitGroup
		for range readerWorkers {
			readerWG.Add(1)
			go func() {
				defer readerWG.Done()
				for range itersPerWorker {
					report, evalErr := store.EvaluateDeadCode(ctx, DeadCodeOptions{WorktreeRoot: root})
					if evalErr != nil {
						errCh <- fmt.Errorf("EvaluateDeadCode: %w", evalErr)
						return
					}
					if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
						errCh <- fmt.Errorf("torn snapshot under concurrency: truth=%+v blockers=%+v", report.Truth, report.Analysis.ObservedBlockers)
						return
					}
				}
			}()
		}

		readerWG.Wait()
		stopWriter.Store(true)
		writerWG.Wait()
		close(errCh)

		if writerErr != nil {
			t.Fatalf("concurrent writer failed: %v", writerErr)
		}
		for err := range errCh {
			t.Fatal(err)
		}
	})
}
