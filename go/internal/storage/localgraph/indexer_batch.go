// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	writeTxMaxRetries = 3
	writeTxBaseDelay  = 25 * time.Millisecond
)

// testBeforeParseFileHook is an optional test-only hook invoked immediately
// before reading/parsing each file inside parseChangedFilesParallel so tests
// can deterministically assert that no SQLite write lock is held during I/O
// and parsing. Always nil in production.
var testBeforeParseFileHook func(relPath string)

// testBeforeFinalizeBatchHook is an optional test-only hook invoked right
// before finalize batch index tx begins, allowing tests to simulate
// interruption between file batch commits and final edge resolution.
var testBeforeFinalizeBatchHook func() error

func (s *Store) runWriteTxWithRetry(ctx context.Context, op string, fn func(*sql.Tx) error) error {
	var lastErr error
	delay := writeTxBaseDelay

	for attempt := 0; attempt <= writeTxMaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}

		err := s.runWriteTxOnce(ctx, op, fn)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrStoreBusy) {
			return err
		}
		lastErr = err
		if attempt == writeTxMaxRetries {
			break
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%s: %w", op, ctx.Err())
		case <-timer.C:
		}
		delay *= 2
	}
	return lastErr
}

func (s *Store) runWriteTxOnce(ctx context.Context, op string, fn func(*sql.Tx) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return s.wrapDBErr("begin "+op, err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return s.wrapDBErr("commit "+op, err)
	}
	return nil
}

// applyIndexChanges parses all changed files outside any SQLite transaction
// and commits graph mutations using short BEGIN IMMEDIATE transactions with
// bounded retry/backoff on ErrStoreBusy.
func (s *Store) applyIndexChanges(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	cleanTree bool,
	deletedPaths []string,
	changed []discoveredFile,
	changedModules []string,
	workers int,
	isColdOrFull bool,
	skippedPaths []string,
	skippedBlockers []SkippedFileBlocker,
	unsupported UnsupportedFileSummary,
) (incrementalTxResult, error) {
	if len(changed) <= parseBatchSize {
		parsed, counts, err := parseChangedFilesParallel(ctx, changed, workers)
		if err != nil {
			return incrementalTxResult{}, fmt.Errorf("parse changed files: %w", err)
		}
		var res incrementalTxResult
		err = s.runWriteTxWithRetry(ctx, "incremental index tx", func(tx *sql.Tx) error {
			var txErr error
			res, txErr = s.applyParsedSingleTx(
				ctx, tx, id, headSHA, indexedAt, cleanTree,
				deletedPaths, changed, parsed, changedModules,
				counts, isColdOrFull, skippedPaths,
			)
			if txErr != nil {
				return txErr
			}
			if err := upsertSkippedFileBlockersTx(ctx, tx, id.WorktreeID, skippedBlockers); err != nil {
				return s.wrapDBErr("upsert skipped file blockers", err)
			}
			if err := upsertUnsupportedFilesTx(ctx, tx, id.WorktreeID, unsupported); err != nil {
				return s.wrapDBErr("upsert unsupported files", err)
			}
			return nil
		})
		return res, err
	}

	return s.applyMultiBatchIndex(
		ctx, id, headSHA, indexedAt, cleanTree,
		deletedPaths, changed, changedModules, workers, isColdOrFull,
		skippedPaths, skippedBlockers, unsupported,
	)
}

func (s *Store) applyMultiBatchIndex(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	cleanTree bool,
	deletedPaths []string,
	changed []discoveredFile,
	changedModules []string,
	workers int,
	isColdOrFull bool,
	skippedPaths []string,
	skippedBlockers []SkippedFileBlocker,
	unsupported UnsupportedFileSummary,
) (incrementalTxResult, error) {
	changedPaths := make([]string, len(changed))
	for i, f := range changed {
		changedPaths[i] = f.RelPath
	}

	affectedNamesSet, priorEdgeCallers, err := s.prepareMultiBatchTx(
		ctx, id, indexedAt, deletedPaths, changedPaths, isColdOrFull,
	)
	if err != nil {
		return incrementalTxResult{}, err
	}

	var totalCounts extractorCounts
	for start := 0; start < len(changed); start += parseBatchSize {
		end := min(len(changed), start+parseBatchSize)
		batch := changed[start:end]

		// Parse strictly outside any SQLite write transaction.
		parsed, batchCounts, parseErr := parseChangedFilesParallel(ctx, batch, workers)
		if parseErr != nil {
			return incrementalTxResult{}, fmt.Errorf("parse file batch: %w", parseErr)
		}
		totalCounts.goAST += batchCounts.goAST
		totalCounts.treeSitter += batchCounts.treeSitter
		totalCounts.lexical += batchCounts.lexical

		batchPaths := make([]string, len(batch))
		for i, f := range batch {
			batchPaths[i] = f.RelPath
		}
		if !isColdOrFull {
			for _, f := range parsed {
				for _, n := range f.Nodes {
					affectedNamesSet[n.Name] = struct{}{}
				}
			}
		}

		if err := s.runWriteTxWithRetry(ctx, "insert file batch tx", func(tx *sql.Tx) error {
			if !isColdOrFull {
				batchCallers, err := queryEdgeCallerPathsTargetingPaths(ctx, tx, id.WorktreeID, batchPaths)
				if err != nil {
					return s.wrapDBErr("query batch edge callers", err)
				}
				for caller := range batchCallers {
					priorEdgeCallers[caller] = struct{}{}
				}
			}
			if err := deleteFilesByPaths(ctx, tx, id.WorktreeID, batchPaths); err != nil {
				return s.wrapDBErr("delete stale batch files", err)
			}
			if err := insertParsedFilesTx(ctx, tx, id.WorktreeID, indexedAt, parsed); err != nil {
				return s.wrapDBErr("insert parsed file batch", err)
			}
			return nil
		}); err != nil {
			return incrementalTxResult{}, err
		}
	}

	if hook := testBeforeFinalizeBatchHook; hook != nil {
		if hookErr := hook(); hookErr != nil {
			return incrementalTxResult{}, fmt.Errorf("finalize batch interrupted: %w", hookErr)
		}
	}

	return s.finalizeMultiBatchTx(
		ctx, id, headSHA, indexedAt, cleanTree,
		deletedPaths, changedPaths, changedModules,
		affectedNamesSet, priorEdgeCallers, totalCounts, isColdOrFull,
		skippedPaths, skippedBlockers, unsupported,
	)
}

func (s *Store) prepareMultiBatchTx(
	ctx context.Context,
	id WorktreeIdentity,
	indexedAt string,
	deletedPaths, changedPaths []string,
	isColdOrFull bool,
) (map[string]struct{}, map[string]struct{}, error) {
	affectedNamesSet := make(map[string]struct{})
	priorEdgeCallers := make(map[string]struct{})
	err := s.runWriteTxWithRetry(ctx, "prepare batch index tx", func(tx *sql.Tx) error {
		if err := upsertWorktreeRowTx(ctx, tx, id, "", indexedAt); err != nil {
			return s.wrapDBErr("upsert pending worktree row", err)
		}
		if err := upsertWorktreeCleanFlagTx(ctx, tx, id.WorktreeID, false); err != nil {
			return s.wrapDBErr("clear worktree clean flag", err)
		}
		if err := upsertWorktreeInProgressTx(ctx, tx, id.WorktreeID, true); err != nil {
			return s.wrapDBErr("mark worktree index in progress", err)
		}
		if isColdOrFull {
			if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE worktree_id = ?`, id.WorktreeID); err != nil {
				return s.wrapDBErr("clear worktree files for full rebuild", err)
			}
			return nil
		}
		removedOrChanged := make([]string, 0, len(deletedPaths)+len(changedPaths))
		removedOrChanged = append(removedOrChanged, deletedPaths...)
		removedOrChanged = append(removedOrChanged, changedPaths...)
		priorNames, err := queryNodeNamesForPaths(ctx, tx, id.WorktreeID, removedOrChanged)
		if err != nil {
			return s.wrapDBErr("query prior node names", err)
		}
		priorCallers, err := queryEdgeCallerPathsTargetingPaths(ctx, tx, id.WorktreeID, removedOrChanged)
		if err != nil {
			return s.wrapDBErr("query prior edge callers", err)
		}
		if err := deleteFilesByPaths(ctx, tx, id.WorktreeID, deletedPaths); err != nil {
			return s.wrapDBErr("delete removed files", err)
		}
		for name := range priorNames {
			affectedNamesSet[name] = struct{}{}
		}
		for caller := range priorCallers {
			priorEdgeCallers[caller] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return affectedNamesSet, priorEdgeCallers, nil
}

func (s *Store) finalizeMultiBatchTx(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	cleanTree bool,
	deletedPaths, changedPaths, changedModules []string,
	affectedNamesSet, priorEdgeCallers map[string]struct{},
	totalCounts extractorCounts,
	isColdOrFull bool,
	skippedPaths []string,
	skippedBlockers []SkippedFileBlocker,
	unsupported UnsupportedFileSummary,
) (incrementalTxResult, error) {
	var res incrementalTxResult
	res.counts = totalCounts

	err := s.runWriteTxWithRetry(ctx, "finalize batch index tx", func(tx *sql.Tx) error {
		var affectedCallers []string
		var err error
		if isColdOrFull {
			affectedCallers = changedPaths
		} else {
			affectedCallers, err = findAffectedCallerPaths(
				ctx, tx, id.WorktreeID, changedPaths, affectedNamesSet, changedModules,
			)
			if err != nil {
				return s.wrapDBErr("find affected caller paths", err)
			}
			affectedCallers = mergeCallerPaths(affectedCallers, priorEdgeCallers, deletedPaths)
		}
		if err := reResolveEdgesForPaths(ctx, tx, id.WorktreeID, affectedCallers); err != nil {
			return s.wrapDBErr("re-resolve edges", err)
		}
		invalidatedSCIP := make([]string, 0, len(deletedPaths)+len(changedPaths)+len(affectedCallers))
		invalidatedSCIP = append(invalidatedSCIP, deletedPaths...)
		invalidatedSCIP = append(invalidatedSCIP, changedPaths...)
		invalidatedSCIP = append(invalidatedSCIP, affectedCallers...)
		if err := pruneSCIPCoveredFilesTx(ctx, tx, id.WorktreeID, invalidatedSCIP, isColdOrFull); err != nil {
			return s.wrapDBErr("prune scip covered files", err)
		}
		res.affectedCount = len(affectedCallers)

		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`, id.WorktreeID).Scan(&res.nodesTotal); err != nil {
			return s.wrapDBErr("count nodes in tx", err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM edges WHERE worktree_id = ?`, id.WorktreeID).Scan(&res.edgesTotal); err != nil {
			return s.wrapDBErr("count edges in tx", err)
		}
		if err := upsertWorktreeRowTx(ctx, tx, id, headSHA, indexedAt); err != nil {
			return s.wrapDBErr("upsert finalized worktree row", err)
		}
		if err := upsertWorktreeCleanFlagTx(ctx, tx, id.WorktreeID, cleanTree); err != nil {
			return s.wrapDBErr("upsert worktree clean flag", err)
		}
		if err := upsertWorktreeInProgressTx(ctx, tx, id.WorktreeID, false); err != nil {
			return s.wrapDBErr("clear worktree in-progress flag", err)
		}
		if err := upsertSkippedFilesTx(ctx, tx, id.WorktreeID, skippedPaths); err != nil {
			return s.wrapDBErr("upsert skipped files", err)
		}
		if err := upsertSkippedFileBlockersTx(ctx, tx, id.WorktreeID, skippedBlockers); err != nil {
			return s.wrapDBErr("upsert skipped file blockers", err)
		}
		if err := upsertUnsupportedFilesTx(ctx, tx, id.WorktreeID, unsupported); err != nil {
			return s.wrapDBErr("upsert unsupported files", err)
		}
		return nil
	})
	if err != nil {
		return incrementalTxResult{}, err
	}
	return res, nil
}
