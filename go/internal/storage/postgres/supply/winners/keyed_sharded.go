// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ResweepWinnersKeyedShard consumes one hash-partitioned shard (shardID in
// 0..shardCount-1) of the winners staging and dirty-log queues under its
// per-shard advisory lock and reconciles only the disjoint canonical_key
// partition owned by that shard (#11940).
//
// When shardCount <= 1 it delegates directly to the legacy single-flight
// ResweepWinnersKeyed path. When shardCount == 16 up to 16 shard ticks execute
// concurrently with zero cross-shard lock contention, while staying mutually
// exclusive with full sweeps and audits via the shared/exclusive resweep
// advisory lock.
func (s SupplyChainImpactWinnersStore) ResweepWinnersKeyedShard(
	ctx context.Context,
	shardID, shardCount int,
) (contractsupply.SupplyChainImpactWinnersResweep, error) {
	if shardCount <= 1 {
		return s.ResweepWinnersKeyed(ctx)
	}
	var none contractsupply.SupplyChainImpactWinnersResweep
	if shardCount != SupplyChainImpactWinnersShardCount {
		return none, fmt.Errorf("supply chain impact winners shard count must be 1 or %d, got %d", SupplyChainImpactWinnersShardCount, shardCount)
	}
	if shardID < 0 || shardID >= shardCount {
		return none, fmt.Errorf("supply chain impact winners shard id %d out of range [0,%d)", shardID, shardCount)
	}
	if s.DB == nil {
		return none, fmt.Errorf("supply chain impact winners database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return none, fmt.Errorf("supply chain impact winners database must support transactions")
	}
	if ready, err := s.reconcileWinnersShardCutoverIfNeeded(ctx, beginner, shardCount); err != nil {
		return none, err
	} else if !ready {
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	if err := s.fanOutWinnersStagingScopeIfNeeded(ctx, beginner, shardCount); err != nil {
		return none, err
	}

	var tx db.Transaction
	var claimed bool
	err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseClaim, func() error {
		var err error
		if tx, err = beginner.Begin(ctx); err != nil {
			tx = nil
			return fmt.Errorf("begin supply chain impact winners shard %d resweep: %w", shardID, err)
		}
		if err := s.pinResweepStatementTimeout(ctx, tx); err != nil {
			return err
		}
		claimed, err = claimSupplyChainImpactWinnersShard(ctx, tx, shardID)
		return err
	})
	if tx != nil {
		defer func() {
			if tx != nil {
				_ = tx.Rollback()
			}
		}()
	}
	if err != nil {
		return none, err
	}
	if !claimed {
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	stored, err := readWinnersContract(ctx, tx)
	if err != nil {
		return none, err
	}
	if stored.HasVersion && stored.StoredVersion > stored.BinaryVersion {
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	if swept, handled, err := s.shardTickSweepExclusion(ctx, tx, shardID, shardCount); err != nil || handled {
		return swept, err
	}
	bounds := s.chunkBounds()
	var collapsed winnersStagingCollapseOutcome
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCollapse, func() error {
		var err error
		collapsed, err = collapseWinnersStagingShardFact(ctx, tx, shardID, int64(s.StagingCollapseMaxRows))
		return err
	}); err != nil {
		return none, err
	}
	s.Instruments.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, collapsed.Rows)

	prevGlobal, err := readWinnersOptionalGlobalWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	var tickStamp time.Time
	var admitted int64
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseConsume, func() error {
		var err error
		if tickStamp, err = scanWinnersTime(ctx, tx, selectWinnersKeyedTickClockSQL, "read supply chain impact winners tick clock"); err != nil {
			return err
		}
		admitted, err = admitWinnersDirtyWindowShard(ctx, tx, shardID, bounds.DirtyRows)
		return err
	}); err != nil {
		return none, err
	}
	result := contractsupply.SupplyChainImpactWinnersResweep{
		Path:       telemetry.SupplyChainImpactWinnersPathKeyed,
		ShardID:    shardID,
		ShardCount: shardCount,
	}
	if admitted == 0 {
		if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseStamp, func() error {
			return stampWinnersShardIdleHorizon(ctx, tx, tickStamp, shardID, shardCount, &result)
		}); err != nil {
			return none, err
		}
	} else {
		reason, err := s.runKeyedShard(ctx, tx, bounds, tickStamp, shardID, shardCount, &result)
		if err != nil {
			return none, err
		}
		switch {
		case reason != "" && collapsed.truncated():
			if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseStamp, func() error {
				return stampWinnersShardIdleHorizon(ctx, tx, tickStamp, shardID, shardCount, &result)
			}); err != nil {
				return none, err
			}
			result.Bounded = true
			s.Instruments.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
		case reason != "":
			// Never upgrade the shared resweep lock to exclusive in-tx; roll back
			// and re-acquire the exclusive resweep lock to start or join the full sweep.
			if err := tx.Rollback(); err != nil {
				return none, fmt.Errorf("roll back over-cap shard %d tick before full sweep: %w", shardID, err)
			}
			tx = nil
			return s.startKeyedCapSweepExclusiveReason(ctx, beginner, shardID, shardCount, reason)
		}
	}
	globalWatermark, err := readWinnersOptionalGlobalWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	result.Watermark = globalWatermark
	wakeCtx, deferredRequeues := pgshared.DeferWakeRequeues(ctx)
	shouldWake := shouldWakeWinnersShard(shardID, prevGlobal, globalWatermark)
	if shouldWake {
		if err := s.wakeWinnersWaits(wakeCtx, tx, globalWatermark); err != nil {
			return none, err
		}
	}
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCommit, tx.Commit); err != nil {
		return none, fmt.Errorf("commit supply chain impact winners shard %d resweep: %w", shardID, err)
	}
	deferredRequeues.Flush(ctx, s.Instruments)
	if shouldWake {
		s.wakeWinnersWaitsAfterCommit(ctx, globalWatermark)
	}
	return result, nil
}

func shouldWakeWinnersShard(shardID int, prevGlobal, globalWatermark time.Time) bool {
	return !globalWatermark.IsZero() && (shardID == 0 || prevGlobal.IsZero() || globalWatermark.After(prevGlobal))
}

// fanOutWinnersStagingScopeIfNeeded folds staged scope marks into dirty_log
// across all shards 0..shardCount-1 in a short dedicated transaction so every
// shard sees every scope activation and operator suppression overlay.
func (s SupplyChainImpactWinnersStore) fanOutWinnersStagingScopeIfNeeded(
	ctx context.Context,
	beginner db.Beginner,
	shardCount int,
) error {
	var hasScope bool
	if err := scanWinnersStagingRow(ctx, s.DB, hasWinnersStagingScopeMarksSQL, "probe staged winners scope marks", nil, &hasScope); err != nil || !hasScope {
		return err
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin supply chain impact winners scope fanout: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.pinResweepStatementTimeout(ctx, tx); err != nil {
		return err
	}
	claimed, err := claimSupplyChainImpactWinnersScopeFanout(ctx, tx)
	if err != nil || !claimed {
		return err
	}
	maxRows := int64(s.StagingCollapseMaxRows)
	if maxRows <= 0 {
		maxRows = defaultWinnersStagingCollapseMaxRows
	}
	var staged, lo, bound int64
	if err := scanWinnersStagingRow(ctx, tx, selectWinnersStagingScopeBoundSQL, "read winners scope staging bound", []any{maxRows}, &staged, &lo, &bound); err != nil {
		return err
	}
	if staged == 0 {
		return nil
	}
	var groups, deleted int64
	if err := scanWinnersStagingRow(ctx, tx, fanOutWinnersStagingScopeSQL, "fan out winners staged scope marks", []any{lo, bound, shardCount}, &groups, &deleted); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit supply chain impact winners scope fanout: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, deleted)
	return nil
}

func (s SupplyChainImpactWinnersStore) shardTickSweepExclusion(
	ctx context.Context,
	tx db.Transaction,
	shardID, shardCount int,
) (contractsupply.SupplyChainImpactWinnersResweep, bool, error) {
	running, target, err := peekWinnersFullSweep(ctx, tx)
	if err != nil || !running {
		return contractsupply.SupplyChainImpactWinnersResweep{}, false, err
	}
	switch {
	case target > SupplyChainImpactWinnersContractVersion:
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true, ShardID: shardID, ShardCount: shardCount}, true, nil
	case target == SupplyChainImpactWinnersContractVersion:
		if shardID != 0 {
			return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, true, nil
		}
		if err := tx.Rollback(); err != nil {
			return contractsupply.SupplyChainImpactWinnersResweep{}, true, fmt.Errorf("roll back shard 0 before running full sweep: %w", err)
		}
		res, err := s.WithShardCount(shardCount).sweepWinnersFull(ctx, keyedCapSweepRequest)
		return res, true, err
	default:
		return contractsupply.SupplyChainImpactWinnersResweep{}, false, nil
	}
}

func collapseWinnersStagingShardFact(
	ctx context.Context,
	tx db.Transaction,
	shardID int,
	maxRows int64,
) (winnersStagingCollapseOutcome, error) {
	if maxRows <= 0 {
		maxRows = defaultWinnersStagingCollapseMaxRows
	}
	var staged, lo, bound int64
	if err := scanWinnersStagingRow(ctx, tx, selectWinnersStagingShardFactBoundSQL, "read winners shard staging bound", []any{shardID, maxRows}, &staged, &lo, &bound); err != nil {
		return winnersStagingCollapseOutcome{}, err
	}
	if staged == 0 {
		return winnersStagingCollapseOutcome{}, nil
	}
	saved, err := scanWinnersStagingText(ctx, tx, readWinnersStagingWorkMemSQL, "read supply chain impact winners collapse work_mem")
	if err != nil {
		return winnersStagingCollapseOutcome{}, err
	}
	if _, err := scanWinnersStagingText(ctx, tx, setWinnersStagingWorkMemSQL, "scope supply chain impact winners collapse work_mem", winnersStagingCollapseWorkMem); err != nil {
		return winnersStagingCollapseOutcome{}, err
	}
	var outcome winnersStagingCollapseOutcome
	if err := scanWinnersStagingRow(ctx, tx, collapseWinnersStagingShardFactSQL, "collapse winners shard fact staging rows", []any{shardID, lo, bound}, &outcome.Groups, &outcome.Rows); err != nil {
		return winnersStagingCollapseOutcome{}, err
	}
	if _, err := scanWinnersStagingText(ctx, tx, restoreWinnersStagingWorkMemSQL, "restore supply chain impact winners collapse work_mem", saved); err != nil {
		return winnersStagingCollapseOutcome{}, err
	}
	outcome.Split = staged > maxRows
	return outcome, nil
}

func admitWinnersDirtyWindowShard(ctx context.Context, tx db.Transaction, shardID int, limit int64) (int64, error) {
	if _, err := tx.ExecContext(ctx, createWinnersKeyedConsumedSQL); err != nil {
		return 0, fmt.Errorf("admit supply chain impact winners shard dirty window: %w", err)
	}
	if _, err := tx.ExecContext(ctx, admitWinnersKeyedWindowShardSQL, shardID, limit); err != nil {
		return 0, fmt.Errorf("admit supply chain impact winners shard dirty window: %w", err)
	}
	if _, err := tx.ExecContext(ctx, indexWinnersKeyedConsumedSeqSQL); err != nil {
		return 0, fmt.Errorf("index supply chain impact winners consumed rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, analyzeWinnersKeyedConsumedSQL); err != nil {
		return 0, fmt.Errorf("analyze supply chain impact winners consumed rows: %w", err)
	}
	return scanWinnersInt64(ctx, tx, countWinnersKeyedConsumedSQL, "count admitted shard dirty rows")
}

func buildWinnersKeyedIdentsPhaseShard(
	ctx context.Context,
	tx db.Transaction,
	shardID int,
	scopeRows int64,
) (winnersScopeExpansion, error) {
	return buildWinnersKeyedIdentsPhaseWith(ctx, tx, scopeRows, func(ctx context.Context, tx db.Transaction, pair winnersScopePair) (int64, error) {
		res, err := tx.ExecContext(ctx, insertWinnersKeyedScopePairIdentsShardSQL, pair.scope, pair.generation, shardID)
		if err != nil {
			return 0, fmt.Errorf("expand supply chain impact winners shard scope pair: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count supply chain impact winners shard scope pair rows: %w", err)
		}
		return n, nil
	})
}

func (s SupplyChainImpactWinnersStore) runKeyedShard(
	ctx context.Context,
	tx db.Transaction,
	bounds winnersChunkBounds,
	tickStamp time.Time,
	shardID, shardCount int,
	result *contractsupply.SupplyChainImpactWinnersResweep,
) (string, error) {
	var over bool
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseBuildIdents, func() error {
		expansion, err := buildWinnersKeyedIdentsPhaseShard(ctx, tx, shardID, bounds.ScopeRows)
		if err != nil {
			return err
		}
		result.ScopePairsExpanded = expansion.pairsExpanded
		result.ScopePairsDeferred = expansion.pairsDeferred
		result.ScopeRowsExpanded = expansion.rowsExpanded
		// Record scope-pair outcome counts on shard 0 only so K=16 fan-out
		// preserves 1x scope_pairs_total semantics (mirroring ScopeMarks,
		// NVDScopeRowsPerHour, and TriggerCaptured), while every shard records
		// its own rowsExpanded so total expanded rows stay conserved and every
		// shard records its own deferred pairs on the dedicated per-shard
		// deferral counter (#11964) so off-shard-0 deferrals are never silent.
		if shardID == 0 {
			s.Instruments.RecordSupplyChainImpactWinnersScopeExpansion(ctx,
				expansion.pairsExpanded-expansion.pairsEmpty, expansion.pairsEmpty, expansion.pairsDeferred, expansion.rowsExpanded)
		} else if expansion.rowsExpanded > 0 {
			s.Instruments.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 0, 0, 0, expansion.rowsExpanded)
		}
		if expansion.pairsDeferred > 0 {
			s.Instruments.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, expansion.pairsDeferred)
		}
		idents, err := scanWinnersInt64(ctx, tx, countWinnersKeyedIdentsSQL, "count keyed shard identifiers")
		if err != nil {
			return err
		}
		over, err = s.overKeyedCap(ctx, tx, idents)
		return err
	}); err != nil {
		return "", err
	}
	if over {
		return telemetry.SupplyChainImpactWinnersFullReasonKeyedCap, nil
	}
	chunk, err := s.runKeyedActiveFactsPhase(ctx, tx, bounds, result)
	if err != nil {
		return "", err
	}
	if chunk.scannedVolumeEscape {
		s.noteScannedVolumeEscape(ctx, chunk, bounds)
		return telemetry.SupplyChainImpactWinnersFullReasonScannedVolume, nil
	}
	return "", s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseApply, func() error {
		tally, remaining, remainingMin, upperBound, skips, err := settleWinnersKeyedDirtyLogShard(ctx, tx, shardID, &result.ScopeRemainderConverted)
		if err != nil {
			return err
		}
		result.SettleSkippedNotInChunk = skips.NotInChunk
		result.SettleSkippedVersionMismatch = skips.VersionMismatch
		s.Instruments.RecordSupplyChainImpactWinnersSettleSkipped(ctx, telemetry.SupplyChainImpactWinnersSettleSkipNotInChunk, result.SettleSkippedNotInChunk)
		s.Instruments.RecordSupplyChainImpactWinnersSettleSkipped(ctx, telemetry.SupplyChainImpactWinnersSettleSkipVersionMismatch, result.SettleSkippedVersionMismatch)
		s.Instruments.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, result.ScopeRemainderConverted)
		result.Identifiers = tally.total()
		result.TriggerCaptured = tally.triggerSources()
		result.Remaining, result.RemainingUpperBound = remaining, upperBound
		result.Bounded = chunk.Truncated || chunk.budgetTruncated || remaining > 0 || result.ScopePairsDeferred > 0
		candidate := tickStamp
		if remaining > 0 {
			if candidate, err = horizonCandidate(remainingMin); err != nil {
				return err
			}
		}
		applySQL := applyWinnersKeyedShardSQL
		if chunk.KeyPresenceProbe {
			applySQL = applyWinnersKeyedTop1ShardSQL
		}
		if err := applyWinnersKeyedShardWithSQL(ctx, tx, candidate, shardID, shardCount, result, applySQL); err != nil {
			return err
		}
		return claimSupplyChainImpactWinnersEnrichmentFirstCarry(ctx, tx, true, candidate)
	})
}

func settleWinnersKeyedDirtyLogShard(
	ctx context.Context,
	tx db.Transaction,
	shardID int,
	converted *int64,
) (winnersCaptureTally, int64, sql.NullTime, bool, winnersSettleSkips, error) {
	if n, err := convertWinnersKeyedScopeRemainder(ctx, tx); err != nil {
		return nil, 0, sql.NullTime{}, false, winnersSettleSkips{}, err
	} else if converted != nil {
		*converted = n
	}
	tally, err := queryWinnersDrainTally(ctx, tx, "applied shard winners dirty rows", deleteWinnersKeyedAppliedDirtyShardSQL, shardID)
	if err != nil {
		return nil, 0, sql.NullTime{}, false, winnersSettleSkips{}, err
	}
	skips, err := countWinnersKeyedSettleSkips(ctx, tx)
	if err != nil {
		return nil, 0, sql.NullTime{}, false, winnersSettleSkips{}, err
	}
	remaining, remainingMin, upperBound, err := readWinnersShardResidual(ctx, tx, shardID)
	if err != nil {
		return nil, 0, sql.NullTime{}, false, winnersSettleSkips{}, err
	}
	return tally, remaining, remainingMin, upperBound, skips, nil
}

func stampWinnersShardIdleHorizon(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
	shardID, shardCount int,
	result *contractsupply.SupplyChainImpactWinnersResweep,
) error {
	remaining, remainingMin, upperBound, err := readWinnersShardResidual(ctx, tx, shardID)
	if err != nil {
		return err
	}
	result.Remaining, result.RemainingUpperBound = remaining, upperBound
	candidate := tickStamp
	if remaining > 0 {
		result.Bounded = true
		if candidate, err = horizonCandidate(remainingMin); err != nil {
			return err
		}
	}
	prev, err := readWinnersPreStampShardWatermark(ctx, tx, shardID)
	if err != nil {
		return err
	}
	var stamped sql.NullTime
	if err := scanWinnersStagingRow(ctx, tx, stampWinnersShardWatermarkSQL, "stamp supply chain impact winners shard watermark",
		[]any{candidate, shardID, shardCount}, &stamped); err != nil {
		return err
	}
	result.PreviousWatermark = prev
	return nil
}

func applyWinnersKeyedShardWithSQL(
	ctx context.Context,
	tx db.Transaction,
	candidate time.Time,
	shardID, shardCount int,
	result *contractsupply.SupplyChainImpactWinnersResweep,
	applySQL string,
) error {
	prev, err := readWinnersPreStampShardWatermark(ctx, tx, shardID)
	if err != nil {
		return err
	}
	var stamped sql.NullTime
	if err := scanWinnersStagingRow(ctx, tx, applySQL, "apply supply chain impact winners shard keyed resweep",
		[]any{candidate, shardID, shardCount},
		&result.Inserted, &result.Updated, &result.Deleted, &result.Unchanged, &result.Keys, &stamped); err != nil {
		return err
	}
	result.PreviousWatermark = prev
	return nil
}

var _ contractsupply.SupplyChainImpactWinnersShardedKeyedRebuilder = SupplyChainImpactWinnersStore{}
