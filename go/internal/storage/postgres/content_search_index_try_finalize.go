// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres //nolint:dirgate // search-index lifecycle stays with the schema lane in root; the content/ leaf is the writer store, a different concern (#13538)

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ContentSearchIndexTryOutcome is what one TryEnsureContentSearchIndexes call
// did. The set is closed.
type ContentSearchIndexTryOutcome string

// The ContentSearchIndexTryOutcome values.
const (
	// ContentSearchIndexTryBuilt: this call built the four trigram indexes,
	// analyzed both tables, and published ready.
	ContentSearchIndexTryBuilt ContentSearchIndexTryOutcome = "built"
	// ContentSearchIndexTryAlreadyReady: under the lock the state was already
	// ready with valid indexes; nothing was claimed or built.
	ContentSearchIndexTryAlreadyReady ContentSearchIndexTryOutcome = "already_ready"
	// ContentSearchIndexTryLockBusy: another session held the finalizer lock
	// (a claim, a build, or a failure publication), so this call did not wait.
	// A session that holds the lock to claim goes on to build, so the build is
	// left to it; an abandoned claim is reclaimed by a later call.
	ContentSearchIndexTryLockBusy ContentSearchIndexTryOutcome = "lock_busy"
)

// TryEnsureContentSearchIndexes is the non-waiting twin of
// EnsureContentSearchIndexes for background pollers (#9964). It runs the same
// two-phase lifecycle: a committed claim that makes the state 'building', then
// the build, ANALYZE, exact-shape check, and ready publication in one
// transaction. Each phase takes the finalizer advisory lock with
// pg_try_advisory_xact_lock instead of pg_advisory_xact_lock, so a caller never
// queues behind a build another session is running. The claim already reclaims
// any state that is not ready with valid indexes, including a 'building' row
// whose builder died; the lock is what keeps a live build from being reclaimed,
// because its builder holds it for the whole build transaction.
//
// A failure after the claim publishes 'failed' under the same non-waiting
// pg_try_advisory_xact_lock so a poll never blocks even on error: if another
// session holds the lock it owns the lifecycle publication, and otherwise this
// call marks the row failed immediately so the next poll retries without
// waiting for the abandoned-claim timeout. A failure in the claim phase changes
// nothing and publishes nothing.
func TryEnsureContentSearchIndexes(ctx context.Context, database db.Beginner) (ContentSearchIndexTryOutcome, error) {
	if database == nil {
		return "", fmt.Errorf("executor is required")
	}
	acquired, claimed, err := tryClaimContentSearchIndexBuild(ctx, database)
	if err != nil {
		return "", err
	}
	if !acquired {
		return ContentSearchIndexTryLockBusy, nil
	}
	if !claimed {
		return ContentSearchIndexTryAlreadyReady, nil
	}

	tx, err := database.Begin(ctx)
	if err != nil {
		return "", errors.Join(
			fmt.Errorf("begin content search index finalization: %w", err),
			tryMarkContentSearchIndexBuildFailed(database),
		)
	}
	defer func() { _ = tx.Rollback() }()
	acquired, err = tryContentSearchIndexFinalizerLock(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return "", errors.Join(
			fmt.Errorf("try lock content search index finalization: %w", err),
			tryMarkContentSearchIndexBuildFailed(database),
		)
	}
	if !acquired {
		return ContentSearchIndexTryLockBusy, nil
	}
	built, err := ensureContentSearchIndexesInTransaction(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return "", errors.Join(err, tryMarkContentSearchIndexBuildFailed(database))
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return "", errors.Join(
			fmt.Errorf("commit content search index finalization: %w", err),
			tryMarkContentSearchIndexBuildFailed(database),
		)
	}
	if !built {
		return ContentSearchIndexTryAlreadyReady, nil
	}
	return ContentSearchIndexTryBuilt, nil
}

// tryClaimContentSearchIndexBuild commits the 'building' claim under a
// non-waiting finalizer lock. acquired is false when another session holds the
// lock; claimed is false when the state was already ready with valid indexes.
func tryClaimContentSearchIndexBuild(ctx context.Context, database db.Beginner) (acquired, claimed bool, err error) {
	tx, err := database.Begin(ctx)
	if err != nil {
		return false, false, fmt.Errorf("begin content search index build claim: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	acquired, err = tryContentSearchIndexFinalizerLock(ctx, tx)
	if err != nil {
		return false, false, fmt.Errorf("try lock content search index build claim: %w", err)
	}
	if !acquired {
		return false, false, nil
	}
	claim, err := tx.ExecContext(ctx, contentSearchIndexClaimBuildSQL)
	if err != nil {
		return false, false, fmt.Errorf("claim content search index build: %w", err)
	}
	rows, err := claim.RowsAffected()
	if err != nil {
		return false, false, fmt.Errorf("read content search index build claim: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, false, fmt.Errorf("commit content search index build claim: %w", err)
	}
	return true, rows == 1, nil
}

// tryContentSearchIndexFinalizerLock takes the transaction-scoped finalizer
// lock without waiting and reports whether it was granted.
func tryContentSearchIndexFinalizerLock(ctx context.Context, queryer db.Queryer) (bool, error) {
	rows, err := queryer.QueryContext(ctx, contentSearchIndexFinalizerTryLockSQL)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, fmt.Errorf("content search index finalizer try lock returned no row")
	}
	var acquired bool
	if err := rows.Scan(&acquired); err != nil {
		return false, fmt.Errorf("scan content search index finalizer try lock: %w", err)
	}
	return acquired, rows.Err()
}

// tryMarkContentSearchIndexBuildFailed records 'failed' under a non-waiting
// finalizer lock so the try path never queues behind a concurrent holder. If
// the lock is busy another session owns the lifecycle publication and this
// call skips cleanly.
func tryMarkContentSearchIndexBuildFailed(database db.Beginner) error {
	failedCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := database.Begin(failedCtx)
	if err != nil {
		return fmt.Errorf("begin content search index failure publication: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	acquired, err := tryContentSearchIndexFinalizerLock(failedCtx, tx)
	if err != nil {
		return fmt.Errorf("try lock content search index failure publication: %w", err)
	}
	if !acquired {
		return nil
	}
	if _, err := tx.ExecContext(failedCtx, contentSearchIndexPublishFailedSQL); err != nil {
		return fmt.Errorf("publish content search indexes failed: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit content search index failure publication: %w", err)
	}
	return nil
}
