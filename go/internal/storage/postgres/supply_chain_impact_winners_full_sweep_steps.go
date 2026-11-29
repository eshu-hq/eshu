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

// Batch and final steps of the bounded full winners sweep (#11119). Each runs
// in the step transaction the driver opened, after it claimed the resweep
// advisory lock and re-read the sweep row under it.

// createWinnersFullSweepTempsSQL creates the batch's working temps in the
// shapes the range statement and the shipped chunk statements read. The drop
// first matches the full walk's lifecycle (dropWinnersFullChunkTempSQL).
var createWinnersFullSweepTempsSQL = []string{
	dropWinnersFullChunkTempSQL,
	createWinnersKeyedIdentsSQL,
	createWinnersFullSweepNarrowSQL,
	createWinnersKeyedActiveFactsNarrowSQL,
}

// createWinnersFullSweepNarrowSQL creates the probe temp the range statement
// stages copies into: the presence probe's output columns.
const createWinnersFullSweepNarrowSQL = `
CREATE TEMP TABLE winners_keyed_narrow (fact_id text, scope_id text, generation_id text) ON COMMIT DROP
`

// abortWinnersFullSweepSQL ends a running sweep without a stamp: the gate
// closed mid-sweep, and the single-transaction full that runs next rebuilds
// and stamps the whole table.
const abortWinnersFullSweepSQL = `
UPDATE ` + winnersFullSweepTable + ` SET
    target_contract_version = NULL, s_start = NULL, supports_ready = NULL,
    cursor_package_id = NULL, cursor_repository_id = NULL, cursor_subject_digest = NULL,
    cursor_c0 = NULL, cursor_advisory_id = NULL, ranges_done = FALSE,
    updated_at = clock_timestamp()
WHERE singleton = 1 AND full_id = $1::bigint AND s_start IS NOT NULL`

// abortWinnersFullSweep runs abortWinnersFullSweepSQL.
func abortWinnersFullSweep(ctx context.Context, tx db.Transaction, fullID int64) error {
	if _, err := tx.ExecContext(ctx, abortWinnersFullSweepSQL, fullID); err != nil {
		return fmt.Errorf("abort bounded full winners sweep: %w", err)
	}
	return nil
}

// winnersFullSweepRange is the range statement's one row.
type winnersFullSweepRange struct {
	Entries  int64
	IsLast   bool
	Oversize bool
	Hi       *WinnersAuditRangeIdent
	Copies   int64
	Idents   int64
	Drained  int64
}

// runWinnersFullSweepRange runs the range statement for the sweep's cursor.
func runWinnersFullSweepRange(ctx context.Context, tx db.Transaction, cursor *WinnersAuditRangeIdent, budget int64) (winnersFullSweepRange, error) {
	var out winnersFullSweepRange
	rows, err := tx.QueryContext(ctx, winnersFullSweepRangeSQL(cursor), winnersFullSweepRangeArgs(budget, cursor)...)
	if err != nil {
		return out, fmt.Errorf("read bounded full winners sweep range: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return out, fmt.Errorf("read bounded full winners sweep range: %w", err)
		}
		return out, fmt.Errorf("read bounded full winners sweep range: statement returned no row")
	}
	var hi [5]*string
	if err := rows.Scan(&out.Entries, &out.IsLast, &out.Oversize, &hi[0], &hi[1], &hi[2], &hi[3], &hi[4],
		&out.Copies, &out.Idents, &out.Drained); err != nil {
		return out, fmt.Errorf("scan bounded full winners sweep range: %w", err)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("read bounded full winners sweep range: %w", err)
	}
	out.Hi = winnersFullSweepRangeCursor(out.IsLast, hi)
	return out, nil
}

// winnersFullSweepRangeCursor is the cursor the batch advances to. On the
// last range hi_* holds the identifier below the tail (or nothing), which is
// not a cut: the batch then advances to the NULL cursor with ranges_done set.
// Any NULL part outside the last range is a statement fault, read as no
// cursor so the advance's shape check fails closed.
func winnersFullSweepRangeCursor(isLast bool, hi [5]*string) *WinnersAuditRangeIdent {
	if isLast {
		return nil
	}
	for _, part := range hi {
		if part == nil {
			return nil
		}
	}
	return &WinnersAuditRangeIdent{*hi[0], *hi[1], *hi[2], *hi[3], *hi[4]}
}

// winnersFullSweepBatchHook is a test seam, nil in production: the live
// halving proof sets it through SetWinnersFullSweepBatchHookForTest to plant a
// real server-side statement_timeout in batches above a budget.
var winnersFullSweepBatchHook func(ctx context.Context, tx db.Transaction, budget int64) error

// batchWinnersFullSweepStep runs one batch and commits it with the cursor
// advance. A lost compare-and-set rolls the whole batch back.
func (s SupplyChainImpactWinnersStore) batchWinnersFullSweepStep(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
	budget int64,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
	// Fold staging into the dirty log first (#11119 M5 fallback): the range
	// statement then drains the folded marks of its interval through the
	// fact-key index, and staging needs no per-batch scan.
	if _, err := collapseWinnersStaging(ctx, tx, int64(s.StagingCollapseMaxRows)); err != nil {
		return none, err
	}
	for _, stmt := range createWinnersFullSweepTempsSQL {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return none, fmt.Errorf("create bounded full winners sweep temps: %w", err)
		}
	}
	if hook := winnersFullSweepBatchHook; hook != nil {
		if err := hook(ctx, tx, budget); err != nil {
			return none, err
		}
	}
	rng, err := runWinnersFullSweepRange(ctx, tx, sweep.Cursor, budget)
	if err != nil {
		return none, err
	}
	if !rng.IsLast && rng.Hi == nil {
		return none, fmt.Errorf("read bounded full winners sweep range: a closed range returned a NULL cursor part")
	}
	inserted, updated, deleted, unchanged, err := applyWinnersFullSweepBatch(ctx, tx, sweep.SStart)
	if err != nil {
		return none, err
	}
	counts := winnersFullSweepCounts{
		Copies: rng.Entries, Identifiers: rng.Idents, Drained: rng.Drained,
		Inserted: inserted, Updated: updated, Deleted: deleted, Unchanged: unchanged,
	}
	advanced, err := advanceWinnersFullSweep(ctx, tx, winnersFullSweepAdvance{
		FullID: sweep.FullID, Lo: sweep.Cursor, Hi: rng.Hi, Last: rng.IsLast, Counts: counts,
	})
	if err != nil {
		return none, err
	}
	if advanced == nil {
		return winnersFullSweepOutcome{Step: winnersFullSweepStepLostRace, Sweep: sweep}, nil
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit bounded full winners sweep batch: %w", err)
	}
	return winnersFullSweepOutcome{Step: winnersFullSweepStepBatch, Batch: counts, Sweep: *advanced}, nil
}

// applyWinnersFullSweepBatch runs the shipped chunk statements over the
// range statement's staged probe output, unchanged: the active-facts build,
// the operator facts, rank and apply. stamp is S_start, the materialized_at
// of every row the batch writes.
func applyWinnersFullSweepBatch(ctx context.Context, tx db.Transaction, stamp time.Time) (inserted, updated, deleted, unchanged int64, err error) {
	for _, step := range []struct{ what, sql string }{
		{"analyze probe", analyzeWinnersKeyedNarrowSQL},
		{"build active facts", insertWinnersFullChunkActiveFactsSQL},
		{"analyze active facts", analyzeWinnersKeyedActiveFactsSQL},
		{"add operator facts", addWinnersKeyedOperatorFactsNarrowFromSupportsSQL},
	} {
		if _, err := tx.ExecContext(ctx, step.sql); err != nil {
			return 0, 0, 0, 0, fmt.Errorf("bounded full winners sweep batch %s: %w", step.what, err)
		}
	}
	err = scanWinnersStagingRow(ctx, tx, applyWinnersFullChunkSQL, "apply bounded full winners sweep batch",
		[]any{stamp}, &inserted, &updated, &deleted, &unchanged)
	return inserted, updated, deleted, unchanged, err
}

// finishWinnersFullSweepStep is the final transaction: it folds what staging
// still holds, stamps GREATEST(prev, LEAST(S_start, residual_min - 1us)) and
// the contract, claims the enrichment first-carry at S_start, closes the
// sweep, commits, and wakes the waiting set after the commit.
func (s SupplyChainImpactWinnersStore) finishWinnersFullSweepStep(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
	if _, err := collapseWinnersStaging(ctx, tx, int64(s.StagingCollapseMaxRows)); err != nil {
		return none, err
	}
	previous, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	if err := runWinnersFullStamp(ctx, tx, sweep.SStart); err != nil {
		return none, err
	}
	if err := stampWinnersContract(ctx, tx); err != nil {
		return none, err
	}
	if err := claimSupplyChainImpactWinnersEnrichmentFirstCarry(ctx, tx, false, sweep.SStart); err != nil {
		return none, err
	}
	finished, err := finishWinnersFullSweep(ctx, tx, sweep.FullID, nil)
	if err != nil {
		return none, err
	}
	if finished == nil {
		return winnersFullSweepOutcome{Step: winnersFullSweepStepLostRace, Sweep: sweep}, nil
	}
	result := winnersFullSweepResult(sweep)
	result.PreviousWatermark = previous
	if result.Remaining, result.RemainingUpperBound, err = countWinnersFullResidual(ctx, tx); err != nil {
		return none, err
	}
	if result.Watermark, err = scanWinnersTime(ctx, tx, selectWinnersWatermarkSQL, "read committed supply chain impact winners watermark"); err != nil {
		return none, err
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit bounded full winners sweep final stamp: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepFinish(ctx)
	// The stamp committed; a failed wake is counted by the waiting-wake
	// signal (outcome error) and the next maintainer commit wakes the same
	// waits, so it does not fail the sweep.
	_ = s.wakeWinnersFullSweepAfterCommit(ctx, result.Watermark)
	return winnersFullSweepOutcome{
		Step: winnersFullSweepStepFinished, Result: result, Sweep: *finished,
		SweepSeconds: time.Since(sweep.StartedAt).Seconds(),
	}, nil
}

// winnersFullSweepResult maps the sweep totals to the full-path result.
func winnersFullSweepResult(sweep winnersFullSweep) supplychaincore.SupplyChainImpactWinnersResweep {
	c := sweep.Counts
	return supplychaincore.SupplyChainImpactWinnersResweep{
		Path:     telemetry.SupplyChainImpactWinnersPathFull,
		Inserted: c.Inserted, Updated: c.Updated, Deleted: c.Deleted, Unchanged: c.Unchanged,
		Identifiers: c.Drained,
	}
}
