// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Persisted cursor of the bounded full winners resweep (#11119, option B of
// the binding ruling). The full runs as a start transaction, short batch
// transactions and one final transaction; the singleton row of migration 371
// carries the sweep between them. It reuses the audit sweep's compare-and-set
// primitive (supply_chain_impact_winners_audit_sweep.go): the cursor advances
// in the same transaction as the batch's drains and winner writes, matched on
// full_id and the five cursor columns with IS NOT DISTINCT FROM, so the NULL
// start cursor matches NULL and a lost race updates zero rows.

// Copies budget of one batch, in covering_winner_idx (migration 366) entries.
// The sizes come from QA replica reads only (50K entries in 13.3 to 16.2 s at
// three key positions, 100K in 25 to 31 s; the largest identifier holds 2,373
// copies); the primary is unmeasured, so every call slow-starts at the floor
// (#11119 round-3 ruling decision 5).
const (
	// WinnersFullSweepMaxCopies is the largest budget the adaptive sizing
	// grows to.
	WinnersFullSweepMaxCopies int64 = 50000
	// WinnersFullSweepMinCopies is the starting budget of every sweep call
	// and the floor halving stops at. It stays above the largest measured
	// identifier so an oversize identifier is an exception, not the common
	// batch.
	WinnersFullSweepMinCopies int64 = 2500
	// WinnersFullSweepBatchTarget is the batch wall time the budget adapts
	// to. The 60 s statement_timeout is a guard, never the mechanism.
	WinnersFullSweepBatchTarget = 20 * time.Second
)

// nextWinnersFullSweepBudget adapts the copies budget after a committed
// batch: halve when the batch ran over the target, double when it ran under a
// quarter of it, and clamp to [WinnersFullSweepMinCopies,
// WinnersFullSweepMaxCopies]. A zero or negative budget reads as the floor,
// the slow start.
func nextWinnersFullSweepBudget(budget int64, elapsed time.Duration) int64 {
	if budget <= 0 {
		return WinnersFullSweepMinCopies
	}
	switch {
	case elapsed > WinnersFullSweepBatchTarget:
		budget /= 2
	case elapsed < WinnersFullSweepBatchTarget/4:
		budget *= 2
	}
	return min(max(budget, WinnersFullSweepMinCopies), WinnersFullSweepMaxCopies)
}

// halveWinnersFullSweepBudget is the budget a batch retries at after it
// aborted on statement_timeout or the step deadline: half, never below the
// floor. ok is false when budget is already at or below the floor, so the
// abort is the call's error rather than a retry (a pinned test budget below
// the floor never grows to it).
func halveWinnersFullSweepBudget(budget int64) (next int64, ok bool) {
	if budget <= WinnersFullSweepMinCopies {
		return budget, false
	}
	return max(budget/2, WinnersFullSweepMinCopies), true
}

// winnersFullSweepTable is the singleton sweep row (migration 371).
const winnersFullSweepTable = "supply_chain_impact_winners_full_sweep"

// winnersFullSweepColumns is the sweep row in scanWinnersFullSweep order.
const winnersFullSweepColumns = `full_id, target_contract_version, s_start, prev_watermark, supports_ready,
    cursor_package_id, cursor_repository_id, cursor_subject_digest, cursor_c0, cursor_advisory_id, ranges_done,
    batches_done, copies_scanned, identifiers, marks_drained, inserted, updated, deleted, unchanged, started_at,
    reason, drained_by_source::text`

// selectWinnersFullSweepSQL reads the sweep row, creating it on first use
// (#7961: the migration stays DDL only). The CTE's insert is invisible to
// the outer read, so the UNION returns one row either way.
const selectWinnersFullSweepSQL = `
WITH created AS (
    INSERT INTO ` + winnersFullSweepTable + ` (singleton) VALUES (1)
    ON CONFLICT (singleton) DO NOTHING
    RETURNING ` + winnersFullSweepColumns + `
)
SELECT * FROM created
UNION ALL
SELECT ` + winnersFullSweepColumns + `
FROM ` + winnersFullSweepTable + `
WHERE singleton = 1`

// startWinnersFullSweepSQL starts a sweep by compare-and-set on the full_id
// the caller read: $2 target contract, $3 S_start, $4 previous watermark, $5
// the supports-ready gate the sweep pins, $6 the start reason. It resets the
// cursor, the ranges-done flag, the counters and the drained tally, so a restarted sweep (a newer target or
// a flipped gate) never resumes the cursor of the sweep it replaces. Zero
// rows means another pod started or finished one first.
const startWinnersFullSweepSQL = `
UPDATE ` + winnersFullSweepTable + ` SET
    full_id = full_id + 1,
    target_contract_version = $2::bigint,
    s_start = $3::timestamptz,
    prev_watermark = $4::timestamptz,
    supports_ready = $5::boolean,
    reason = $6::text,
    drained_by_source = '{}'::jsonb,
    cursor_package_id = NULL, cursor_repository_id = NULL, cursor_subject_digest = NULL,
    cursor_c0 = NULL, cursor_advisory_id = NULL, ranges_done = FALSE,
    batches_done = 0, copies_scanned = 0, identifiers = 0, marks_drained = 0,
    inserted = 0, updated = 0, deleted = 0, unchanged = 0,
    started_at = clock_timestamp(),
    updated_at = clock_timestamp()
WHERE singleton = 1
  AND full_id = $1::bigint
RETURNING ` + winnersFullSweepColumns

// winnersFullSweepCursorMatch is the shared compare-and-set predicate of the
// advance and the finish: same sweep, still running, same cursor ($2..$6).
// The advance adds NOT ranges_done and the finish adds ranges_done.
const winnersFullSweepCursorMatch = `WHERE singleton = 1
  AND full_id = $1::bigint
  AND s_start IS NOT NULL
  AND ROW(cursor_package_id, cursor_repository_id, cursor_subject_digest, cursor_c0, cursor_advisory_id)
      IS NOT DISTINCT FROM ROW($2::text, $3::text, $4::text, $5::text, $6::text)`

// advanceWinnersFullSweepSQL moves the cursor from $2..$6 to $7..$11 and
// adds the batch counts $12..$18 and sets the drained tally to $20 (the
// caller's running sum by capture source). $19 marks the batch that read the open last
// range: it sets ranges_done (the cursor is then NULL), so a pod that dies
// before the final transaction leaves "only the final stamp is left", never
// a NULL cursor that reads as "start over" (#11119 review P2-1). It runs last
// in the batch transaction.
const advanceWinnersFullSweepSQL = `
UPDATE ` + winnersFullSweepTable + ` SET
    cursor_package_id = $7::text,
    cursor_repository_id = $8::text,
    cursor_subject_digest = $9::text,
    cursor_c0 = $10::text,
    cursor_advisory_id = $11::text,
    ranges_done = $19::boolean,
    batches_done = batches_done + 1,
    copies_scanned = copies_scanned + $12::bigint,
    identifiers = identifiers + $13::bigint,
    marks_drained = marks_drained + $14::bigint,
    inserted = inserted + $15::bigint,
    updated = updated + $16::bigint,
    deleted = deleted + $17::bigint,
    unchanged = unchanged + $18::bigint,
    drained_by_source = $20::jsonb,
    updated_at = clock_timestamp()
` + winnersFullSweepCursorMatch + `
  AND NOT ranges_done
RETURNING ` + winnersFullSweepColumns

// finishWinnersFullSweepSQL ends the sweep in the final transaction, after
// the watermark and contract stamps: it clears the running state and
// records the completed sweep, including last_full_s_start (the S_start
// that discharges the supports-ready full_needed, round-3 ruling decision 3;
// SET reads the pre-update s_start). It matches only a sweep whose ranges
// are all done, so a final transaction can never close a sweep mid-walk.
const finishWinnersFullSweepSQL = `
UPDATE ` + winnersFullSweepTable + ` SET
    last_full_completed_at = clock_timestamp(),
    last_full_seconds = EXTRACT(EPOCH FROM clock_timestamp() - started_at)::double precision,
    last_full_batches = batches_done,
    last_full_s_start = s_start,
    target_contract_version = NULL, s_start = NULL, supports_ready = NULL,
    cursor_package_id = NULL, cursor_repository_id = NULL, cursor_subject_digest = NULL,
    cursor_c0 = NULL, cursor_advisory_id = NULL, ranges_done = FALSE,
    updated_at = clock_timestamp()
` + winnersFullSweepCursorMatch + `
  AND ranges_done
RETURNING ` + winnersFullSweepColumns

// winnersFullSweep is the persisted sweep row.
type winnersFullSweep struct {
	FullID         int64
	TargetContract int64
	// Running reports a sweep in progress (s_start is set).
	Running       bool
	SStart        time.Time
	PrevWatermark time.Time
	SupportsReady bool
	// Cursor is the last identifier of the last committed batch; nil before
	// the first batch and after the last one.
	Cursor *WinnersAuditRangeIdent
	// RangesDone reports that the batch over the open last range committed:
	// only the final transaction is left.
	RangesDone  bool
	BatchesDone int64
	Counts      winnersFullSweepCounts
	StartedAt   time.Time
	// Reason is the start reason of the sweep row (kept after the finish).
	Reason string
	// DrainedBySource sums the dirty_version of the marks the committed
	// batches drained, by capture source.
	DrainedBySource winnersCaptureTally
}

// winnersFullSweepCounts are the per-sweep (and per-batch) totals.
type winnersFullSweepCounts struct {
	Copies, Identifiers, Drained, Inserted, Updated, Deleted, Unchanged int64
}

// winnersFullSweepAdvance is one batch's compare-and-set.
type winnersFullSweepAdvance struct {
	FullID int64
	Lo, Hi *WinnersAuditRangeIdent
	// Last marks the batch over the open last range; Hi is then nil.
	Last   bool
	Counts winnersFullSweepCounts
	// Drained is the sweep's drained tally after this batch: the row's
	// DrainedBySource plus the batch's drains.
	Drained winnersCaptureTally
}

// scanWinnersFullSweep scans one row of winnersFullSweepColumns.
func scanWinnersFullSweep(rows db.Rows) (winnersFullSweep, error) {
	var (
		out                             winnersFullSweep
		target                          sql.NullInt64
		sStart, prev, started           sql.NullTime
		ready                           sql.NullBool
		pkg, repo, digest, c0, advisory sql.NullString
		reason, drained                 sql.NullString
		c                               = &out.Counts
	)
	if err := rows.Scan(&out.FullID, &target, &sStart, &prev, &ready, &pkg, &repo, &digest, &c0, &advisory,
		&out.RangesDone, &out.BatchesDone, &c.Copies, &c.Identifiers, &c.Drained, &c.Inserted, &c.Updated, &c.Deleted, &c.Unchanged,
		&started, &reason, &drained); err != nil {
		return winnersFullSweep{}, err
	}
	out.Reason = reason.String
	tally, err := decodeWinnersCaptureTally(drained.String)
	if err != nil {
		return winnersFullSweep{}, fmt.Errorf("decode winners full sweep drained tally: %w", err)
	}
	out.DrainedBySource = tally
	out.TargetContract, out.Running, out.SupportsReady = target.Int64, sStart.Valid, ready.Bool
	out.SStart, out.PrevWatermark, out.StartedAt = sStart.Time.UTC(), prev.Time.UTC(), started.Time.UTC()
	if pkg.Valid {
		out.Cursor = &WinnersAuditRangeIdent{pkg.String, repo.String, digest.String, c0.String, advisory.String}
	}
	return out, nil
}

// queryWinnersFullSweepRow runs a statement that returns at most one sweep
// row. It returns nil, nil on zero rows (a lost compare-and-set).
func queryWinnersFullSweepRow(ctx context.Context, q db.Queryer, what, query string, args ...any) (*winnersFullSweep, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s winners full sweep: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("%s winners full sweep: %w", what, err)
		}
		return nil, nil
	}
	sweep, err := scanWinnersFullSweep(rows)
	if err != nil {
		return nil, fmt.Errorf("scan %s winners full sweep: %w", what, err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s winners full sweep: %w", what, err)
	}
	return &sweep, nil
}

// readWinnersFullSweep reads the sweep row, creating it on first use.
func readWinnersFullSweep(ctx context.Context, q db.Queryer) (winnersFullSweep, error) {
	sweep, err := queryWinnersFullSweepRow(ctx, q, "read", selectWinnersFullSweepSQL)
	if err != nil {
		return winnersFullSweep{}, err
	}
	if sweep == nil {
		return winnersFullSweep{}, fmt.Errorf("read winners full sweep: statement returned no row")
	}
	return *sweep, nil
}

// startWinnersFullSweep starts a sweep over the row read at fullID. nil
// means another pod moved the row first.
func startWinnersFullSweep(ctx context.Context, tx db.Transaction, fullID, target int64,
	sStart, prev time.Time, supportsReady bool, reason string,
) (*winnersFullSweep, error) {
	var prevArg any
	if !prev.IsZero() {
		prevArg = prev
	}
	return queryWinnersFullSweepRow(ctx, tx, "start", startWinnersFullSweepSQL,
		fullID, target, sStart, prevArg, supportsReady, reason)
}

// advanceWinnersFullSweep runs one batch's compare-and-set. A nil Hi writes
// the NULL cursor of the open last range. nil, nil means another pod
// advanced this batch first: the caller rolls the batch back.
func advanceWinnersFullSweep(ctx context.Context, tx db.Transaction, a winnersFullSweepAdvance) (*winnersFullSweep, error) {
	args := []any{a.FullID}
	args = append(args, winnersAuditCursorArgs(a.Lo)...)
	args = append(args, winnersAuditCursorArgs(a.Hi)...)
	c := a.Counts
	drained, err := encodeWinnersCaptureTally(a.Drained)
	if err != nil {
		return nil, fmt.Errorf("encode winners full sweep drained tally: %w", err)
	}
	args = append(args, c.Copies, c.Identifiers, c.Drained, c.Inserted, c.Updated, c.Deleted, c.Unchanged, a.Last, drained)
	return queryWinnersFullSweepRow(ctx, tx, "advance", advanceWinnersFullSweepSQL, args...)
}

// finishWinnersFullSweep ends the sweep at cursor lo. nil, nil means the row
// moved under the final transaction: the caller rolls the final stamp back.
func finishWinnersFullSweep(ctx context.Context, tx db.Transaction, fullID int64, lo *WinnersAuditRangeIdent) (*winnersFullSweep, error) {
	args := append([]any{fullID}, winnersAuditCursorArgs(lo)...)
	return queryWinnersFullSweepRow(ctx, tx, "finish", finishWinnersFullSweepSQL, args...)
}

// winnersFullSweepControlStatements are the sweep-row statements.
func winnersFullSweepControlStatements() []string {
	return []string{selectWinnersFullSweepSQL, startWinnersFullSweepSQL, advanceWinnersFullSweepSQL, finishWinnersFullSweepSQL}
}

// winnersFullSweepBatchStatements are the statements one batch transaction
// runs: the range probe with its interval drains and the cursor advance. No
// batch statement may read or write the watermark or the contract.
func winnersFullSweepBatchStatements() []string {
	return []string{
		winnersFullSweepFirstRangeSQL,
		winnersFullSweepNextRangeSQL,
		advanceWinnersFullSweepSQL,
	}
}

// winnersFullGuard is what the full's contract re-read under the resweep lock
// stops on.
type winnersFullGuard int

const (
	// The zero value is no guard; no sweep request uses it (ResweepWinners,
	// the only unguarded full, reads no contract).
	_ winnersFullGuard = iota
	// winnersFullUnlessCurrent stops on a stored version at or above the
	// binary's (ResweepWinnersUnlessCurrent, #11117).
	winnersFullUnlessCurrent
	// winnersFullUnlessNewer stops on a stored version above the binary's
	// (ResweepWinnersUnlessNewer, #10880 PR-C1).
	winnersFullUnlessNewer
)

// stopsOn reports the result the full returns without writing, and true, when
// the stored contract stops it under this guard.
func (g winnersFullGuard) stopsOn(stored supplychaincore.SupplyChainImpactWinnersContract) (supplychaincore.SupplyChainImpactWinnersResweep, bool) {
	if !stored.HasVersion {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, false
	}
	switch {
	case g == winnersFullUnlessCurrent && stored.StoredVersion >= stored.BinaryVersion:
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, ContractCurrent: true}, true
	case g == winnersFullUnlessNewer && stored.StoredVersion > stored.BinaryVersion:
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, true
	}
	return supplychaincore.SupplyChainImpactWinnersResweep{}, false
}
