// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Sweep-start prefold (#11836 round-7 ruling C). The start records the scope
// marks it sees in the dirty log, and the final drains only those; a batch
// drains only the fact marks of its own interval. A start whose own staging
// collapse was cut by the per-transaction budget left pre-start marks staged.
// The batches folded them after the start, so the first QA sweep finished
// with 13,762 scope marks captured before S_start still queued and its stamp
// one microsecond under the oldest of them. A sweep therefore starts only in
// a transaction whose own collapse folded everything its bound read saw:
// otherwise the transaction commits that collapse as a prefold step and the
// call repeats. The keyed-cap start keeps the same rule; there the tick
// commits the collapse with the idle-branch horizon stamp and reports
// Bounded, so the next tick folds the next budget. The recording and final
// delete statements are unchanged. A mark whose INSERT ran before the start
// but committed after it, and a mark re-marked during the sweep, still stay
// queued with the stamp under them.

// selectWinnersFullSweepPreStartLeftSQL counts, by kind, the marks queued in
// the dirty log or still staged that were captured before $1 (the sweep's
// S_start): the pre-start marks the final leaves queued. It runs in the
// final transaction after the scope drain, for the finish log line only.
const selectWinnersFullSweepPreStartLeftSQL = `
SELECT m.kind, count(*)
FROM (
    SELECT kind FROM supply_chain_impact_winners_dirty_log WHERE captured_at < $1
    UNION ALL
    SELECT kind FROM ` + winnersStagingTable + ` WHERE captured_at < $1
) AS m
GROUP BY m.kind
`

// commitWinnersFullSweepPrefold commits a sweep step whose staging collapse
// was budget-truncated in place of a start: the collapse is the only write.
// The outcome reports the rows folded and the staging residual the next step
// meets.
func (s SupplyChainImpactWinnersStore) commitWinnersFullSweepPrefold(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
	collapsed winnersStagingCollapseOutcome,
) (winnersFullSweepOutcome, error) {
	residual, err := countWinnersStagingResidual(ctx, tx, "count staging residual after the sweep prefold")
	if err != nil {
		return winnersFullSweepOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return winnersFullSweepOutcome{}, fmt.Errorf("commit bounded full winners sweep prefold: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
	return winnersFullSweepOutcome{
		Step: winnersFullSweepStepPrefold, Sweep: sweep,
		PrefoldRows: collapsed.rows, StagingResidual: residual.count, StagingResidualUpperBound: residual.upperBound,
	}, nil
}

// readWinnersFullSweepStartResidual reads the staging residual a start that
// passed the prefold rule still sees (rows that committed during the start
// transaction), for the start log line.
func readWinnersFullSweepStartResidual(ctx context.Context, tx db.Transaction, out *winnersFullSweepOutcome) error {
	residual, err := countWinnersStagingResidual(ctx, tx, "count staging residual at the sweep start")
	if err != nil {
		return err
	}
	out.StagingResidual, out.StagingResidualUpperBound = residual.count, residual.upperBound
	return nil
}

// readWinnersFullSweepPreStartLeft reads the pre-start marks the final leaves
// queued, by kind, into out.
func readWinnersFullSweepPreStartLeft(ctx context.Context, tx db.Transaction, sStart time.Time, out *winnersFullSweepOutcome) error {
	rows, err := tx.QueryContext(ctx, selectWinnersFullSweepPreStartLeftSQL, sStart)
	if err != nil {
		return fmt.Errorf("count bounded full winners sweep pre-start marks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			return fmt.Errorf("scan bounded full winners sweep pre-start marks: %w", err)
		}
		switch kind {
		case "scope":
			out.PreStartScopeLeft = n
		case "fact":
			out.PreStartFactLeft = n
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count bounded full winners sweep pre-start marks: %w", err)
	}
	return rows.Close()
}

// prefoldKeyedCapSweep is the keyed-cap side of ruling C: an over-cap tick
// whose own collapse was budget-truncated starts no sweep. It deleted no
// admitted row, so it stamps the idle-branch horizon over everything still
// queued, reports Bounded, and the caller wakes and commits the collapse; the
// maintainer re-ticks at once and the next tick folds the next budget.
func (s SupplyChainImpactWinnersStore) prefoldKeyedCapSweep(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
	collapsed winnersStagingCollapseOutcome,
	result *supplychaincore.SupplyChainImpactWinnersResweep,
) error {
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseStamp, func() error {
		return stampWinnersIdleHorizon(ctx, tx, tickStamp, result)
	}); err != nil {
		return err
	}
	result.Bounded = true
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
	s.logger().InfoContext(ctx, "supply chain impact winners keyed-cap sweep start deferred: prefolded staging",
		slog.Int64("prefold_rows", collapsed.rows),
		slog.Int64("remaining", result.Remaining),
		slog.Bool("remaining_upper_bound", result.RemainingUpperBound),
		slog.Time("watermark", result.Watermark))
	return nil
}

// stampWinnersIdleHorizon is the stamp of a tick that applied nothing: it
// counts what is still queued in the log and in staging after the tick's
// collapse, stamps the pre-admission S when nothing is, else the horizon
// over the residual set, and re-reads the committed watermark into result.
// An empty window and the keyed-cap prefold share it.
func stampWinnersIdleHorizon(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
	result *supplychaincore.SupplyChainImpactWinnersResweep,
) error {
	remaining, err := scanWinnersInt64(ctx, tx, countWinnersKeyedRemainingSQL, "count remaining dirty rows")
	if err != nil {
		return err
	}
	var remainingMin sql.NullTime
	if remainingMin, err = selectWinnersRemainingMin(ctx, tx); err != nil {
		return err
	}
	staged, err := countWinnersStagingResidual(ctx, tx, "count remaining staging rows")
	if err != nil {
		return err
	}
	remaining, remainingMin = stagingUnionRemaining(remaining, remainingMin, staged)
	result.Remaining, result.RemainingUpperBound = remaining, staged.upperBound
	candidate := tickStamp
	if remaining > 0 {
		result.Bounded = true
		if candidate, err = horizonCandidate(remainingMin); err != nil {
			return err
		}
	}
	previous, err := stampWinnersWatermark(ctx, tx, candidate)
	if err != nil {
		return err
	}
	result.PreviousWatermark = previous
	watermark, err := scanWinnersTime(ctx, tx, selectWinnersWatermarkSQL, "read committed supply chain impact winners watermark")
	if err != nil {
		return err
	}
	result.Watermark = watermark
	return nil
}
