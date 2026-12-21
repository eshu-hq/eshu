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
// closed mid-sweep, or a restart the call cannot prove its start reason for.
// It deletes no mark: the next start is a new sweep from a NULL cursor that
// records its own scope-mark set.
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
	Hi       *winnersFullSweepIdent
	Copies   int64
	Idents   int64
	Drained  int64
	// BySource is the drained marks by capture source.
	BySource winnersCaptureTally
}

// runWinnersFullSweepRange runs the range statement for the sweep's cursor.
func runWinnersFullSweepRange(ctx context.Context, tx db.Transaction, cursor *winnersFullSweepIdent, budget int64) (winnersFullSweepRange, error) {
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
	var bySource string
	if err := rows.Scan(&out.Entries, &out.IsLast, &out.Oversize, &hi[0], &hi[1], &hi[2], &hi[3], &hi[4],
		&out.Copies, &out.Idents, &out.Drained, &bySource); err != nil {
		return out, fmt.Errorf("scan bounded full winners sweep range: %w", err)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("read bounded full winners sweep range: %w", err)
	}
	if out.BySource, err = decodeWinnersCaptureTally(bySource); err != nil {
		return out, fmt.Errorf("decode bounded full winners sweep range drained tally: %w", err)
	}
	out.Hi = winnersFullSweepRangeCursor(out.IsLast, hi)
	return out, nil
}

// winnersFullSweepRangeCursor is the cursor the batch advances to. On the
// last range hi_* holds the identifier below the tail (or nothing), which is
// not a cut: the batch then advances to the NULL cursor with ranges_done set.
// Any NULL part outside the last range is a statement fault, read as no
// cursor so the advance's shape check fails closed.
func winnersFullSweepRangeCursor(isLast bool, hi [5]*string) *winnersFullSweepIdent {
	if isLast {
		return nil
	}
	for _, part := range hi {
		if part == nil {
			return nil
		}
	}
	return &winnersFullSweepIdent{*hi[0], *hi[1], *hi[2], *hi[3], *hi[4]}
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
	if _, err := collapseWinnersStagingForShards(ctx, tx, int64(s.StagingCollapseMaxRows), s.effectiveShardCount()); err != nil {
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
	var inserted, updated, deleted, unchanged int64
	if rng.Oversize && winnersKnownExploitedFillCompleted(ctx, tx) {
		inserted, updated, deleted, unchanged, err = s.applyWinnersFullSweepTop1Batch(ctx, tx, sweep.SStart)
	} else {
		inserted, updated, deleted, unchanged, err = applyWinnersFullSweepBatch(ctx, tx, sweep.SStart)
	}
	if err != nil {
		return none, err
	}
	counts := winnersFullSweepCounts{
		Copies: rng.Entries, Identifiers: rng.Idents, Drained: rng.Drained,
		Inserted: inserted, Updated: updated, Deleted: deleted, Unchanged: unchanged,
	}
	advanced, err := advanceWinnersFullSweep(ctx, tx, winnersFullSweepAdvance{
		FullID: sweep.FullID, Lo: sweep.Cursor, Hi: rng.Hi, Last: rng.IsLast, Counts: counts,
		Drained: addWinnersCaptureTally(sweep.DrainedBySource, rng.BySource),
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
		{"add operator facts", addWinnersKeyedOperatorFactsNarrowSQL},
	} {
		if _, err := tx.ExecContext(ctx, step.sql); err != nil {
			return 0, 0, 0, 0, fmt.Errorf("bounded full winners sweep batch %s: %w", step.what, err)
		}
	}
	err = scanWinnersStagingRow(ctx, tx, applyWinnersFullChunkSQL, "apply bounded full winners sweep batch",
		[]any{stamp}, &inserted, &updated, &deleted, &unchanged)
	return inserted, updated, deleted, unchanged, err
}

// dropWinnersFullSweepTop1TempsSQL clears any prior TOP-1 working temps before
// an oversize full-sweep batch creates them.
const dropWinnersFullSweepTop1TempsSQL = `DROP TABLE IF EXISTS ` +
	winnersKeyedTop1NarrowTable + `, winners_keyed_top1_live_gens, ` +
	winnersKeyedTop1ActiveTable + `, ` + winnersKeyedTop1CountsTable + `, ` +
	winnersKeyedTop1OpTable

// insertWinnersFullSweepTop1NarrowSQL probes the batch's staged identifiers
// (winners_keyed_idents) over the covering winner index (migration 538) into
// winners_keyed_top1_narrow: narrow ranking columns only, with no heap/TOAST
// payload fetch. Used by oversize full-sweep batches once the known_exploited
// fill marker is complete (#11442, #12366; #11691 dropped key_presence guards
// and #13021 retired the key-presence fill), so a single hot identifier past
// the sweep's copy budget ranks index-only and detoasts only the winning row
// per canonical key.
var insertWinnersFullSweepTop1NarrowSQL = `INSERT INTO ` + winnersKeyedTop1NarrowTable + `
` + winnersTop1NarrowProbeSelect(winnersKeyedIdentsTable)

// applyWinnersFullSweepTop1SQL applies one full-sweep batch's TOP-1 winner
// select with the full-chunk count tail (no watermark write: the final step
// stamps once). It derives from applyWinnersKeyedTop1BodySQL so write,
// operator-overlay, and delete semantics cannot drift from the TOP-1 keyed
// path.
var applyWinnersFullSweepTop1SQL = applyWinnersKeyedTop1BodySQL + `
SELECT
    (SELECT count(*) FROM changed WHERE is_new),
    (SELECT count(*) FROM changed WHERE NOT is_new),
    (SELECT count(*) FROM deleted),
    (SELECT count(*) FROM winners_now) - (SELECT count(*) FROM changed)
`

// applyWinnersFullSweepTop1Batch ranks and applies an oversize full-sweep
// batch over the marker-gated TOP-1 covering-index path (#11442): it probes
// winners_keyed_idents index-only into winners_keyed_top1_narrow, runs the
// shipped bulk eligibility, per-key count, and active-operator builds, and
// applies winners via per-key winner point lookup (detoasting only the winning
// row per canonical key, never all copies' JSONB payloads).
func (s SupplyChainImpactWinnersStore) applyWinnersFullSweepTop1Batch(
	ctx context.Context,
	tx db.Transaction,
	stamp time.Time,
) (inserted, updated, deleted, unchanged int64, err error) {
	for _, step := range []struct{ what, sql string }{
		{"drop top1 temps", dropWinnersFullSweepTop1TempsSQL},
		{"analyze idents", analyzeWinnersKeyedIdentsSQL},
		{"create top1 narrow", createWinnersKeyedTop1NarrowSQL},
		{"probe top1 narrow", insertWinnersFullSweepTop1NarrowSQL},
	} {
		if _, err := tx.ExecContext(ctx, step.sql); err != nil {
			return 0, 0, 0, 0, fmt.Errorf("bounded full winners sweep TOP-1 batch %s: %w", step.what, err)
		}
	}
	if _, _, err := s.buildWinnersKeyedTop1ActiveFacts(ctx, tx); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("bounded full winners sweep TOP-1 batch build active facts: %w", err)
	}
	err = scanWinnersStagingRow(ctx, tx, applyWinnersFullSweepTop1SQL, "apply bounded full winners sweep TOP-1 batch",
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
	if _, err := collapseWinnersStagingForShards(ctx, tx, int64(s.StagingCollapseMaxRows), s.effectiveShardCount()); err != nil {
		return none, err
	}
	// The recorded scope marks are deleted before the stamp reads the
	// residual minimum (round-3 ruling decision 4), so the stamp is capped
	// only under the marks this sweep did not cover.
	scopeTally, err := drainWinnersFullSweepScopeMarks(ctx, tx, sweep.FullID)
	if err != nil {
		return none, err
	}
	previous, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	if err := runWinnersFullStampForShards(ctx, tx, sweep.SStart, s.ShardCount); err != nil {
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
	result := winnersFullSweepResult(sweep, scopeTally)
	result.PreviousWatermark = previous
	if result.Remaining, result.RemainingUpperBound, err = countWinnersFullResidual(ctx, tx); err != nil {
		return none, err
	}
	// Rows still queued after the finish ask the maintainer to re-tick at
	// once, as the retired in-tick fallback did, instead of idling out the
	// cadence in front of the backlog.
	result.Bounded = result.Remaining > 0
	if result.Watermark, err = scanWinnersTime(ctx, tx, selectWinnersWatermarkSQL, "read committed supply chain impact winners watermark"); err != nil {
		return none, err
	}
	var left winnersFullSweepOutcome
	if err := readWinnersFullSweepPreStartLeft(ctx, tx, sweep.SStart, &left); err != nil {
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
		SweepSeconds:      time.Since(sweep.StartedAt).Seconds(),
		PreStartScopeLeft: left.PreStartScopeLeft, PreStartFactLeft: left.PreStartFactLeft,
	}, nil
}

// winnersFullSweepResult maps the sweep totals to the full-path result: the
// batches' drained marks plus the final scope drain, in total and as the
// trigger-owned sources the maintainer counts at consume.
func winnersFullSweepResult(sweep winnersFullSweep, scopeTally winnersCaptureTally) supplychaincore.SupplyChainImpactWinnersResweep {
	c := sweep.Counts
	tally := addWinnersCaptureTally(sweep.DrainedBySource, scopeTally)
	return supplychaincore.SupplyChainImpactWinnersResweep{
		Path:     telemetry.SupplyChainImpactWinnersPathFull,
		Inserted: c.Inserted, Updated: c.Updated, Deleted: c.Deleted, Unchanged: c.Unchanged,
		Identifiers:     tally.total(),
		TriggerCaptured: tally.triggerSources(),
		FullSweepReason: sweep.Reason,
	}
}
