// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The keyed tick's side of the bounded full sweep (#11119 round-3 ruling
// decision 2). No keyed route reaches the single-transaction full:
//
//   - Rule A (keyed exclusion): under the resweep lock, after the contract
//     re-read, the tick reads the sweep row with a plain SELECT. A running
//     sweep of this binary's target owns the table: the tick rolls back and
//     continues that sweep in continue-only mode, which never starts one. A
//     running sweep of a newer target stands the tick down.
//   - Rule B (keyed cap): a tick whose admitted window expands past the
//     keyed cap deletes no admitted row and runs no rebuild. In the same
//     transaction it starts the sweep by compare-and-set (reason keyed_cap,
//     S_start the tick stamp, the scope-mark set recorded), commits, and
//     continues in the driver. A current-contract sweep may start only in
//     the transaction that proved its reason under the lock.

// peekWinnersFullSweepSQL reads whether a sweep runs and its target, without
// creating the row: zero rows means no sweep ever ran.
const peekWinnersFullSweepSQL = `
SELECT s_start IS NOT NULL, COALESCE(target_contract_version, 0)
FROM ` + winnersFullSweepTable + `
WHERE singleton = 1`

// peekWinnersFullSweep runs peekWinnersFullSweepSQL in the tick transaction.
func peekWinnersFullSweep(ctx context.Context, tx db.Transaction) (running bool, target int64, err error) {
	rows, err := tx.QueryContext(ctx, peekWinnersFullSweepSQL)
	if err != nil {
		return false, 0, fmt.Errorf("read bounded full winners sweep row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		if err := rows.Scan(&running, &target); err != nil {
			return false, 0, fmt.Errorf("scan bounded full winners sweep row: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, 0, fmt.Errorf("read bounded full winners sweep row: %w", err)
	}
	return running, target, nil
}

// keyedCapSweepRequest is the continue-only call the keyed tick hands a
// running or just-started keyed-cap sweep to. It stops only on a newer
// stored contract: the stored contract is current on this route.
var keyedCapSweepRequest = winnersFullSweepRequest{
	guard:        winnersFullUnlessNewer,
	reason:       telemetry.SupplyChainImpactWinnersFullReasonKeyedCap,
	continueOnly: true,
}

// keyedTickSweepExclusion applies rule A in the tick transaction. handled
// reports that the tick must return result: a stand-down, or the continued
// sweep after the tick transaction rolled back.
func (s SupplyChainImpactWinnersStore) keyedTickSweepExclusion(
	ctx context.Context,
	tx db.Transaction,
) (result supplychaincore.SupplyChainImpactWinnersResweep, handled bool, err error) {
	running, target, err := peekWinnersFullSweep(ctx, tx)
	if err != nil || !running {
		return result, false, err
	}
	switch {
	case target > SupplyChainImpactWinnersContractVersion:
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, true, nil
	case target == SupplyChainImpactWinnersContractVersion:
		// The tick wrote nothing yet; releasing its lock lets the sweep's
		// own step transactions take it.
		if err := tx.Rollback(); err != nil {
			return result, true, fmt.Errorf("roll back keyed tick before the running full sweep: %w", err)
		}
		result, err = s.sweepWinnersFull(ctx, keyedCapSweepRequest)
		return result, true, err
	default:
		// An older binary's sweep: its next step stands down on the stored
		// contract, and this tick's stamp restarts any sweep that resumes.
		return result, false, nil
	}
}

// startKeyedCapSweep applies rule B after runKeyedOrFull found the admitted
// window over the keyed cap and the tick's own staging collapse folded every
// staged mark it saw (a truncated one prefolds instead, #11836 ruling C:
// prefoldKeyedCapSweep): in the tick transaction, which still holds the
// lock and deleted no admitted row, it starts the sweep at S_start = the
// tick stamp, records the scope-mark set, commits, and continues the sweep
// in the driver. A lost compare-and-set rolls back through the caller's
// deferred rollback and starts nothing.
func (s SupplyChainImpactWinnersStore) startKeyedCapSweep(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return s.startKeyedCapSweepReason(ctx, tx, tickStamp, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap)
}

// startKeyedCapSweepReason is startKeyedCapSweep for an explicit start
// reason: keyed_cap (#11119 rule B) or scanned_volume (#11442, the first
// identifier alone past twice the scanned-copies budget).
func (s SupplyChainImpactWinnersStore) startKeyedCapSweepReason(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
	reason string,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	var (
		sweep    winnersFullSweep
		started  *winnersFullSweep
		recorded int64
		stored   supplychaincore.SupplyChainImpactWinnersContract
		residual winnersStagingResidual
	)
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseSweepStart, func() error {
		var err error
		if sweep, err = readWinnersFullSweep(ctx, tx); err != nil {
			return err
		}
		if stored, err = readWinnersContract(ctx, tx); err != nil {
			return err
		}
		prev, err := readWinnersPreStampWatermark(ctx, tx)
		if err != nil {
			return err
		}
		started, recorded, err = startWinnersFullSweepInTx(ctx, tx, sweep, reason, tickStamp, prev)
		if err != nil || started == nil {
			return err
		}
		residual, err = countWinnersStagingResidual(ctx, tx, "count staging residual at the keyed-cap sweep start")
		return err
	}); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	if started == nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true}, nil
	}
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCommit, tx.Commit); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, fmt.Errorf("commit keyed-cap full winners sweep start: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepStart(ctx, sweep.Running)
	out := winnersFullSweepOutcome{
		Step: winnersFullSweepStepStarted, Sweep: *started, StoredContract: stored.StoredVersion, ScopeMarksRecorded: recorded,
		StagingResidual: residual.count, StagingResidualUpperBound: residual.upperBound,
	}
	if sweep.Running {
		out.RestartCause = "older_contract"
	}
	winnersFullSweepLoop{instruments: s.Instruments, logger: s.logger()}.logStart(ctx, out)
	req := keyedCapSweepRequest
	req.reason = reason
	return s.sweepWinnersFull(ctx, req)
}

// effectiveShardCount returns the configured shard count (1 or 16).
func (s SupplyChainImpactWinnersStore) effectiveShardCount() int {
	if s.ShardCount > 1 {
		return s.ShardCount
	}
	return 1
}

// startKeyedCapSweepExclusive handles an over-cap sharded tick by acquiring
// the exclusive resweep lock in a fresh transaction, re-validating contract
// and sweep-exclusion invariants, folding staging under #11836 ruling C, and
// starting the bounded full sweep with a fresh tick clock (#11940).
func (s SupplyChainImpactWinnersStore) startKeyedCapSweepExclusive(
	ctx context.Context,
	beginner db.Beginner,
	shardID, shardCount int,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return s.startKeyedCapSweepExclusiveReason(ctx, beginner, shardID, shardCount, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap)
}

// startKeyedCapSweepExclusiveReason is startKeyedCapSweepExclusive for an
// explicit sweep start reason (keyed_cap or scanned_volume, #11442).
func (s SupplyChainImpactWinnersStore) startKeyedCapSweepExclusiveReason(
	ctx context.Context,
	beginner db.Beginner,
	shardID, shardCount int,
	reason string,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, fmt.Errorf("begin exclusive keyed-cap sweep start: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.pinResweepStatementTimeout(ctx, tx); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	claimed, err := claimSupplyChainImpactWinnersResweep(ctx, tx)
	if err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	if !claimed {
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	stored, err := readWinnersContract(ctx, tx)
	if err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	if stored.HasVersion && stored.StoredVersion > stored.BinaryVersion {
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	shardedStore := s.WithShardCount(shardCount)
	if swept, handled, err := shardedStore.keyedTickSweepExclusion(ctx, tx); err != nil || handled {
		return swept, err
	}
	var collapsed winnersStagingCollapseOutcome
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCollapse, func() error {
		var err error
		collapsed, err = collapseWinnersStagingForShards(ctx, tx, int64(s.StagingCollapseMaxRows), shardCount)
		return err
	}); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	s.Instruments.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, collapsed.rows)
	if collapsed.truncated() {
		residual, err := countWinnersStagingResidual(ctx, tx, "count staging residual after keyed-cap shard prefold")
		if err != nil {
			return supplychaincore.SupplyChainImpactWinnersResweep{}, err
		}
		if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCommit, tx.Commit); err != nil {
			return supplychaincore.SupplyChainImpactWinnersResweep{}, fmt.Errorf("commit exclusive keyed-cap sweep prefold: %w", err)
		}
		s.Instruments.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
		return supplychaincore.SupplyChainImpactWinnersResweep{
			Path:                telemetry.SupplyChainImpactWinnersPathKeyed,
			Bounded:             true,
			Remaining:           residual.count,
			RemainingUpperBound: residual.upperBound,
			ShardID:             shardID,
			ShardCount:          shardCount,
		}, nil
	}
	tickStamp, err := scanWinnersTime(ctx, tx, selectWinnersKeyedTickClockSQL, "read exclusive keyed-cap sweep clock")
	if err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	return shardedStore.startKeyedCapSweepReason(ctx, tx, tickStamp, reason)
}

// reconcileWinnersShardCutoverIfNeeded performs one-shot atomic K=1 -> K=16
// reconciliation under the exclusive resweep lock whenever shard 0 carries
// shard_count < shardCount (or un-fanned/un-hashed pre-migration rows exist on
// an uninitialized table): it clones shard 0's watermark row across 0..K-1 so
// readers see zero 503 blip, fans out pending dirty_log scope marks at shard 0
// to 1..K-1, and re-hashes any fact rows whose shard_id disagrees with the
// deterministic 5-tuple hash (#11940). Returns (false, nil) if cutover is needed
// but the exclusive lock is currently held elsewhere.
func (s SupplyChainImpactWinnersStore) reconcileWinnersShardCutoverIfNeeded(
	ctx context.Context,
	beginner db.Beginner,
	shardCount int,
) (bool, error) {
	var needed bool
	if err := scanWinnersStagingRow(ctx, s.DB, needsWinnersShardCutoverSQL, "probe winners shard cutover", []any{shardCount}, &needed); err != nil || !needed {
		return err == nil, err
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin supply chain impact winners shard cutover: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.pinResweepStatementTimeout(ctx, tx); err != nil {
		return false, err
	}
	claimed, err := claimSupplyChainImpactWinnersResweep(ctx, tx)
	if err != nil || !claimed {
		return false, err
	}
	if err := scanWinnersStagingRow(ctx, tx, needsWinnersShardCutoverSQL, "recheck winners shard cutover", []any{shardCount}, &needed); err != nil {
		return false, err
	}
	if !needed {
		return true, nil
	}
	for _, step := range []struct {
		what string
		sql  string
		args []any
	}{
		{"clone shard watermarks", cloneWinnersShardWatermarkCutoverSQL, []any{shardCount}},
		{"fan out dirty_log scope marks", fanOutWinnersDirtyLogScopeCutoverSQL, []any{shardCount}},
		{"rehash staged fact shard ids", rehashWinnersDirtyStagingFactCutoverSQL, nil},
		{"rehash dirty_log fact shard ids", rehashWinnersDirtyLogFactCutoverSQL, nil},
	} {
		if _, err := tx.ExecContext(ctx, step.sql, step.args...); err != nil {
			return false, fmt.Errorf("winners shard cutover (%s): %w", step.what, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit supply chain impact winners shard cutover: %w", err)
	}
	return true, nil
}
