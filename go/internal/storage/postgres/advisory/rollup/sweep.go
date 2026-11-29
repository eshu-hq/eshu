// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"fmt"
	"time"
)

// ShouldRunFullSweep reports whether the singleton state requires an initial
// backfill, resumption of an interrupted sweep, a contract upgrade rebuild, or
// a periodic full-resweep backstop at now.
func (s *Store) ShouldRunFullSweep(state State, now time.Time) bool {
	if state.ContractVersion > ContractVersion {
		return false
	}
	if state.ContractVersion < ContractVersion {
		return true
	}
	if !state.BackfillComplete || state.SweepCursor != "" {
		return true
	}
	interval := s.fullSweepInterval()
	if state.LastFullSweepAt == nil {
		return true
	}
	return now.Sub(*state.LastFullSweepAt) >= interval
}

// RunFullSweep performs an initial backfill or periodic full-resweep backstop
// across all active vulnerability facts starting after the persisted
// sweep_cursor. It holds a session-level Postgres advisory lock on a pinned
// connection for the entire flight, increments the monotonic sweep_id fence,
// streams the grouped rows in ascending advisory_key order, commits writes in
// bounded sorted key batches fenced by (contract_version, sweep_id), drains
// any dirty-scope marks captured during the sweep window, and only then flips
// backfill_complete = TRUE.
func (s *Store) RunFullSweep(ctx context.Context) (SweepResult, error) {
	if s.DB == nil {
		return SweepResult{}, fmt.Errorf("advisory catalog rollup database is required")
	}

	lockCtx, releaseSweepLock, lockAcquired, err := s.acquireSweepFlightLock(ctx)
	if err != nil {
		return SweepResult{}, err
	}
	if !lockAcquired {
		return SweepResult{SkippedLockBusy: true}, nil
	}
	defer releaseSweepLock()

	state, err := s.EnsureState(lockCtx)
	if err != nil {
		return SweepResult{}, sweepLockLossErr(ctx, lockCtx, err)
	}
	if state.ContractVersion > ContractVersion {
		return SweepResult{StoodDown: true}, nil
	}
	if state.ContractVersion < ContractVersion {
		tx, locked, err := s.beginWriteTx(lockCtx, false)
		if err != nil {
			return SweepResult{}, sweepLockLossErr(ctx, lockCtx, err)
		}
		if !locked {
			return SweepResult{SkippedLockBusy: true}, nil
		}
		if _, err := tx.ExecContext(lockCtx, StateUpgradeContractSQL, ContractVersion); err != nil {
			_ = tx.Rollback()
			return SweepResult{}, sweepLockLossErr(ctx, lockCtx, fmt.Errorf("upgrade advisory catalog rollup contract version: %w", err))
		}
		if err := tx.Commit(); err != nil {
			return SweepResult{}, sweepLockLossErr(ctx, lockCtx, fmt.Errorf("commit advisory catalog rollup contract upgrade: %w", err))
		}
	}

	sweepID, prevCursor, stoodDown, locked, err := s.startSweepEpoch(lockCtx)
	if err != nil {
		return SweepResult{}, sweepLockLossErr(ctx, lockCtx, err)
	}
	if stoodDown {
		return SweepResult{StoodDown: true}, nil
	}
	if !locked {
		return SweepResult{SkippedLockBusy: true}, nil
	}

	result := SweepResult{
		SweepID:           sweepID,
		StartedFromCursor: prevCursor,
	}
	batchLimit := s.batchSize()

	readCtx, cancel := context.WithTimeout(lockCtx, s.fullSweepReadTimeout())
	defer cancel()

	rows, err := s.DB.QueryContext(readCtx, FullSweepStreamQuery, prevCursor)
	if err != nil {
		return result, sweepLockLossErr(ctx, lockCtx, fmt.Errorf("stream advisory catalog full sweep: %w", err))
	}
	defer func() { _ = rows.Close() }()

	batch := make([]MaterializedRow, 0, batchLimit)
	flushBatch := func(isFinal bool) (bool, error) {
		upserted, deleted, ok, commitErr := s.commitSweepBatch(lockCtx, sweepID, prevCursor, batch, isFinal)
		if commitErr != nil {
			return false, sweepLockLossErr(ctx, lockCtx, commitErr)
		}
		if !ok {
			result.SkippedLockBusy = true
			return false, nil
		}
		result.BatchesCommitted++
		result.Upserted += upserted
		result.Deleted += deleted
		if len(batch) > 0 {
			prevCursor = batch[len(batch)-1].AdvisoryKey
		}
		batch = batch[:0]
		return true, nil
	}

	for rows.Next() {
		row, scanErr := scanMaterializedRow(rows)
		if scanErr != nil {
			return result, sweepLockLossErr(ctx, lockCtx, fmt.Errorf("scan full sweep advisory catalog row: %w", scanErr))
		}
		result.KeysScanned++
		batch = append(batch, row)
		if len(batch) >= batchLimit {
			ok, flushErr := flushBatch(false)
			if flushErr != nil || !ok {
				return result, flushErr
			}
		}
	}
	if err := rows.Err(); err != nil {
		return result, sweepLockLossErr(ctx, lockCtx, fmt.Errorf("iterate full sweep advisory catalog rows: %w", err))
	}
	_ = rows.Close()

	ok, err := flushBatch(true)
	if err != nil || !ok {
		return result, err
	}

	// Drain any dirty-scope marks captured before or during the sweep window
	// while still holding the exclusive sweep-flight lock so newly ingested
	// advisories converge before backfill_complete flips to TRUE. Each catchup
	// write and dirty-mark delete fences on (contract_version, sweep_id).
	catchupMaxSeq, _, err := s.DirtyQueueDepth(lockCtx)
	if err != nil {
		return result, sweepLockLossErr(ctx, lockCtx, err)
	}
	for catchupMaxSeq > 0 {
		drainRes, drainErr := s.drainDirtyScopesUpTo(lockCtx, catchupMaxSeq, false, sweepID)
		if drainErr != nil {
			return result, sweepLockLossErr(ctx, lockCtx, drainErr)
		}
		if drainRes.SkippedLockBusy {
			result.SkippedLockBusy = true
			return result, nil
		}
		result.CatchupDirtyRowsDrained += drainRes.DirtyRowsDrained
		result.Upserted += drainRes.Upserted
		result.Deleted += drainRes.Deleted
		if drainRes.DirtyRowsDrained == 0 || drainRes.MaxSeq >= catchupMaxSeq || drainRes.DirtyRowsDrained < DefaultDirtyMarkLimit {
			break
		}
	}

	completed, err := s.completeSweepEpoch(lockCtx, sweepID)
	if err != nil {
		return result, sweepLockLossErr(ctx, lockCtx, err)
	}
	if !completed {
		result.SkippedLockBusy = true
		return result, nil
	}
	result.Completed = true
	return result, nil
}

func (s *Store) startSweepEpoch(ctx context.Context) (sweepID int64, cursor string, stoodDown, locked bool, err error) {
	tx, ok, err := s.beginWriteTx(ctx, false)
	if err != nil || !ok {
		return 0, "", false, ok, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	rows, err := tx.QueryContext(ctx, StateStartSweepSQL, ContractVersion)
	if err != nil {
		return 0, "", false, true, fmt.Errorf("start advisory catalog rollup sweep epoch: %w", err)
	}
	if !rows.Next() {
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			err = fmt.Errorf("read advisory catalog rollup sweep epoch: %w", rowsErr)
			return 0, "", false, true, err
		}
		_ = tx.Rollback()
		return 0, "", true, true, nil
	}
	if scanErr := rows.Scan(&sweepID, &cursor); scanErr != nil {
		_ = rows.Close()
		err = fmt.Errorf("scan advisory catalog rollup sweep epoch: %w", scanErr)
		return 0, "", false, true, err
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		err = fmt.Errorf("iterate advisory catalog rollup sweep epoch: %w", rowsErr)
		return 0, "", false, true, err
	}
	_ = rows.Close()

	if err = tx.Commit(); err != nil {
		return 0, "", false, true, fmt.Errorf("commit advisory catalog rollup sweep start: %w", err)
	}
	return sweepID, cursor, false, true, nil
}

func (s *Store) completeSweepEpoch(ctx context.Context, sweepID int64) (bool, error) {
	tx, ok, err := s.beginWriteTx(ctx, false)
	if err != nil || !ok {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.ExecContext(ctx, StateCompleteFullSweepSQL, ContractVersion, sweepID)
	if err != nil {
		return false, fmt.Errorf("complete advisory catalog rollup full sweep state: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected != 1 {
		_ = tx.Rollback()
		return false, nil
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit advisory catalog rollup full sweep completion: %w", err)
	}
	return true, nil
}

func (s *Store) commitSweepBatch(
	ctx context.Context,
	sweepID int64,
	prevCursor string,
	batch []MaterializedRow,
	isFinal bool,
) (upserted, deleted int64, locked bool, err error) {
	tx, ok, err := s.beginWriteTx(ctx, false)
	if err != nil || !ok {
		return 0, 0, ok, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	nextCursor := prevCursor
	if len(batch) > 0 {
		nextCursor = batch[len(batch)-1].AdvisoryKey
	}

	// Fence on (contract_version, sweep_id) BEFORE mutating rollup rows so a
	// superseded sweep can never regress sweep_cursor or delete newer rows.
	var fenceRes interface{ RowsAffected() (int64, error) }
	if isFinal {
		fenceRes, err = tx.ExecContext(ctx, StateClearSweepCursorSQL, ContractVersion, sweepID)
	} else {
		fenceRes, err = tx.ExecContext(ctx, StateAdvanceSweepCursorSQL, ContractVersion, sweepID, nextCursor)
	}
	if err != nil {
		return 0, 0, true, fmt.Errorf("fence advisory catalog rollup sweep cursor: %w", err)
	}
	affected, _ := fenceRes.RowsAffected()
	if affected != 1 {
		_ = tx.Rollback()
		return 0, 0, false, nil
	}

	if len(batch) > 0 {
		upserted, err = upsertSurvivingBatchTx(ctx, tx, batch)
		if err != nil {
			return 0, 0, true, err
		}
		survivingKeys := make([]string, len(batch))
		for i, r := range batch {
			survivingKeys[i] = r.AdvisoryKey
		}
		batchLastKey := batch[len(batch)-1].AdvisoryKey
		res, execErr := tx.ExecContext(
			ctx,
			DeleteStaleRollupRangeSQL,
			prevCursor,
			batchLastKey,
			nonNilStringArray(survivingKeys),
		)
		if execErr != nil {
			err = fmt.Errorf("delete stale advisory_catalog_rollup range: %w", execErr)
			return 0, 0, true, err
		}
		rangeDel, _ := res.RowsAffected()
		deleted += rangeDel
		prevCursor = batchLastKey
	}

	if isFinal {
		res, execErr := tx.ExecContext(ctx, DeleteStaleRollupTailSQL, prevCursor)
		if execErr != nil {
			err = fmt.Errorf("delete stale advisory_catalog_rollup tail: %w", execErr)
			return 0, 0, true, err
		}
		tailDel, _ := res.RowsAffected()
		deleted += tailDel
	}

	if err = tx.Commit(); err != nil {
		return 0, 0, true, fmt.Errorf("commit advisory catalog rollup sweep batch: %w", err)
	}
	return upserted, deleted, true, nil
}
