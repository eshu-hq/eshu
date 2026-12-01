// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Mark coverage of the bounded full winners sweep (#11119 round-3 ruling
// decision 4). A batch drains the kind='fact' marks of its interval. Scope
// marks name a whole scope's identifiers, so no interval holds them: the
// start transaction records the (seq, dirty_version) of every scope mark it
// sees, after one bounded staging collapse, in
// supply_chain_impact_winners_full_sweep_scope_marks keyed by full_id. Every
// batch runs after the start commits, so every recorded mark names a change
// the batches read. The final transaction deletes the recorded marks that
// still match, before the stamp reads the residual minimum; a re-marked row
// carries a higher version and stays queued with the watermark under it.
// Nothing is deleted before the final, so an abort or a restart loses no
// mark, and a stamp written by any binary stays capped under every unapplied
// mark. Both deletes add winnersDirtyTallyCTEs (the NVD baseline trip tally)
// and return marks by capture source.

// winnersFullSweepScopeMarksTable is the start's recorded scope-mark set
// (migration 371).
const winnersFullSweepScopeMarksTable = "supply_chain_impact_winners_full_sweep_scope_marks"

// recordWinnersFullSweepScopeMarksSQL records, for the sweep $1 just
// started, every scope mark the statement sees, and clears the rows of every
// other full_id (an aborted or replaced sweep). The CTE and the insert touch
// disjoint full_ids, so neither sees the other's rows.
const recordWinnersFullSweepScopeMarksSQL = `
WITH cleared AS (
    DELETE FROM ` + winnersFullSweepScopeMarksTable + ` WHERE full_id <> $1::bigint
)
INSERT INTO ` + winnersFullSweepScopeMarksTable + ` (full_id, seq, dirty_version)
SELECT $1::bigint, d.seq, d.dirty_version
FROM supply_chain_impact_winners_dirty_log AS d
WHERE d.kind = 'scope'
ON CONFLICT (full_id, seq) DO NOTHING`

// deleteWinnersFullSweepScopeMarksSQL is the final transaction's scope
// drain: it deletes the recorded scope marks of sweep $1 whose version still
// matches, locked in the global key order (winnersDirtyKeyOrderClause) with
// FOR UPDATE like every other drain, and tallies them by source and into the
// NVD trip tally.
var deleteWinnersFullSweepScopeMarksSQL = `
WITH locked AS (
    SELECT d.seq AS seq
    FROM supply_chain_impact_winners_dirty_log AS d
    JOIN ` + winnersFullSweepScopeMarksTable + ` AS m
      ON m.full_id = $1::bigint AND m.seq = d.seq AND m.dirty_version = d.dirty_version
    WHERE d.kind = 'scope'
    ORDER BY ` + winnersDirtyKeyOrderClause("d") + `
    FOR UPDATE OF d
),
deleted_all AS (
    DELETE FROM supply_chain_impact_winners_dirty_log AS d
    USING locked AS l
    WHERE d.seq = l.seq
    RETURNING d.shard_id, d.source, d.dirty_version, d.kind, d.captured_at, d.advisory_id, d.scope_id
),
deleted AS (
    SELECT source, dirty_version, kind, captured_at, advisory_id, scope_id
    FROM deleted_all
    WHERE shard_id = 0
)` + winnersDirtyTallyCTEs + `
SELECT source, sum(dirty_version)::bigint FROM deleted GROUP BY source
`

// clearWinnersFullSweepScopeMarksSQL drops the finished sweep's recorded
// set in the final transaction.
const clearWinnersFullSweepScopeMarksSQL = `DELETE FROM ` + winnersFullSweepScopeMarksTable + ` WHERE full_id = $1::bigint`

// startWinnersFullSweepInTx starts a sweep over the row read at sweep.FullID
// and records its scope-mark set, in the caller's transaction, which holds
// the resweep lock and proved the start reason under it. sStart is the
// stamp ceiling and prev the watermark the sweep must still find at every
// batch. nil means another pod moved the row first: the caller rolls back.
func startWinnersFullSweepInTx(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
	reason string,
	sStart, prev time.Time,
) (*winnersFullSweep, int64, error) {
	started, err := startWinnersFullSweep(ctx, tx, sweep.FullID, SupplyChainImpactWinnersContractVersion, sStart, prev, true, reason)
	if err != nil || started == nil {
		return started, 0, err
	}
	res, err := tx.ExecContext(ctx, recordWinnersFullSweepScopeMarksSQL, started.FullID)
	if err != nil {
		return nil, 0, fmt.Errorf("record bounded full winners sweep scope marks: %w", err)
	}
	recorded, err := res.RowsAffected()
	if err != nil {
		return nil, 0, fmt.Errorf("count bounded full winners sweep scope marks: %w", err)
	}
	return started, recorded, nil
}

// drainWinnersFullSweepScopeMarks runs the final scope drain for fullID and
// clears the recorded set. It returns the drained marks by source.
func drainWinnersFullSweepScopeMarks(ctx context.Context, tx db.Transaction, fullID int64) (winnersCaptureTally, error) {
	tally, err := queryWinnersDrainTally(ctx, tx, "bounded full winners sweep scope marks", deleteWinnersFullSweepScopeMarksSQL, fullID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, clearWinnersFullSweepScopeMarksSQL, fullID); err != nil {
		return nil, fmt.Errorf("clear bounded full winners sweep scope marks: %w", err)
	}
	return tally, nil
}

// queryWinnersDrainTally runs a drain whose rows are (source, marks) and
// sums them into a tally.
func queryWinnersDrainTally(ctx context.Context, tx db.Transaction, what, query string, args ...any) (winnersCaptureTally, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("drain %s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	tally := winnersCaptureTally{}
	for rows.Next() {
		var source string
		var n int64
		if err := rows.Scan(&source, &n); err != nil {
			return nil, fmt.Errorf("scan drained %s: %w", what, err)
		}
		tally[source] += n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("drain %s: %w", what, err)
	}
	return tally, nil
}

// addWinnersCaptureTally returns the sum of a and b by source, leaving both
// unchanged.
func addWinnersCaptureTally(a, b winnersCaptureTally) winnersCaptureTally {
	out := winnersCaptureTally{}
	for _, t := range []winnersCaptureTally{a, b} {
		for source, n := range t {
			out[source] += n
		}
	}
	return out
}

// decodeWinnersCaptureTally reads a jsonb tally ("" and "{}" are empty).
func decodeWinnersCaptureTally(raw string) (winnersCaptureTally, error) {
	tally := winnersCaptureTally{}
	if raw == "" {
		return tally, nil
	}
	if err := json.Unmarshal([]byte(raw), &tally); err != nil {
		return nil, err
	}
	return tally, nil
}

// encodeWinnersCaptureTally renders a tally as the jsonb text the sweep row
// stores; nil renders "{}".
func encodeWinnersCaptureTally(t winnersCaptureTally) (string, error) {
	if t == nil {
		t = winnersCaptureTally{}
	}
	raw, err := json.Marshal(t)
	return string(raw), err
}

// winnersFullSweepMarkStatements are the statements that decide which scope
// marks a full consumes; they join the v8 contract pin.
func winnersFullSweepMarkStatements() []string {
	return []string{recordWinnersFullSweepScopeMarksSQL, deleteWinnersFullSweepScopeMarksSQL}
}
