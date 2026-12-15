// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// FactRecordsDomainFamilyBackfillMarker names the completion marker stamped
	// once a clean full sweep of fact_records observes zero NULL domain_family rows
	// (#11944 Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillMarker = "fact_records_domain_family_v1"

	// FactRecordsDomainFamilyContractVersion versions the marker row written upon
	// completion of the domain_family backfill.
	FactRecordsDomainFamilyContractVersion = 1

	// DefaultFactRecordsDomainFamilyBackfillBatchesPerPass bounds how many short
	// transactions one leadership pass commits before yielding.
	DefaultFactRecordsDomainFamilyBackfillBatchesPerPass = 25

	// DefaultFactRecordsDomainFamilyBackfillPageSize bounds rows updated per
	// keyset transaction.
	DefaultFactRecordsDomainFamilyBackfillPageSize = 1000

	// DefaultFactRecordsDomainFamilyBackfillPassBudget bounds wall time spent in
	// one leadership pass.
	DefaultFactRecordsDomainFamilyBackfillPassBudget = time.Minute
)

const (
	factRecordsDomainFamilyReadySQL = `
SELECT EXISTS (
    SELECT 1
    FROM fact_records_domain_family_backfill_markers
    WHERE marker_name = $1
)
`
	seedFactRecordsDomainFamilyProgressSQL = `
INSERT INTO fact_records_domain_family_backfill_progress (marker_name)
VALUES ($1)
ON CONFLICT (marker_name) DO NOTHING
`
	lockFactRecordsDomainFamilyProgressSQL = `
SELECT cursor_fact_id, sweep_rows_updated, sweep_number
FROM fact_records_domain_family_backfill_progress
WHERE marker_name = $1
FOR UPDATE
`
	selectFactRecordsDomainFamilyBatchSQL = `
SELECT fact_id, fact_kind
FROM fact_records
WHERE fact_id > $1
  AND domain_family IS NULL
ORDER BY fact_id ASC
LIMIT $2
`
	updateFactRecordsDomainFamilyBatchSQL = `
UPDATE fact_records AS f
SET domain_family = v.domain_family
FROM unnest($1::text[], $2::text[], $3::text[]) AS v(fact_id, fact_kind, domain_family)
WHERE f.fact_id = v.fact_id
  AND f.domain_family IS NULL
  AND f.fact_kind = v.fact_kind
`
	updateFactRecordsDomainFamilyProgressSQL = `
UPDATE fact_records_domain_family_backfill_progress
SET cursor_fact_id = $2,
    sweep_rows_updated = $3,
    sweep_number = $4,
    updated_at = NOW()
WHERE marker_name = $1
`
	markFactRecordsDomainFamilyReadySQL = `
INSERT INTO fact_records_domain_family_backfill_markers (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW())
ON CONFLICT (marker_name) DO UPDATE
    SET contract_version = EXCLUDED.contract_version
`
)

// FactRecordsDomainFamilyBackfillOptions configures one bounded pass of
// RunFactRecordsDomainFamilyBackfillPass.
type FactRecordsDomainFamilyBackfillOptions struct {
	BatchesPerPass int
	PageSize       int
	PassBudget     time.Duration
}

// FactRecordsDomainFamilyBackfillReport summarizes one bounded pass of the
// resumable DB-cursor fact_records.domain_family backfill.
type FactRecordsDomainFamilyBackfillReport struct {
	RowsUpdated   int64
	BatchesRun    int
	SweepComplete bool
	Ready         bool
	AlreadyReady  bool
	MarkedReady   bool
	CursorFactID  string
	SweepNumber   int
}

type factDomainFamilyRow struct {
	factID   string
	factKind string
}

// FactRecordsDomainFamilyReady reports whether the fact_records_domain_family_v1
// completion marker has been stamped.
func FactRecordsDomainFamilyReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, fmt.Errorf("fact_records.domain_family readiness probe requires a queryer")
	}
	rows, err := queryer.QueryContext(ctx, factRecordsDomainFamilyReadySQL, FactRecordsDomainFamilyBackfillMarker)
	if err != nil {
		return false, fmt.Errorf("probe fact_records_domain_family_backfill_markers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("probe fact_records_domain_family_backfill_markers: %w", err)
		}
		return false, nil
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan fact_records_domain_family_backfill_markers: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate fact_records_domain_family_backfill_markers: %w", err)
	}
	return ready, nil
}

// RunFactRecordsDomainFamilyBackfillPass executes one bounded resumable DB-cursor
// pass backfilling NULL fact_records.domain_family rows in keyset order on
// fact_records_pkey.
//
// Invariants (#11944 Stage 2B PR2b):
//   - Fast path: when marker fact_records_domain_family_v1 already exists, returns
//     AlreadyReady=true, Ready=true in one marker query with zero fact_records scan.
//   - Fail closed: every scanned fact_kind is resolved in Go via
//     facts.DomainFamilyForFactKind; any unknown kind rolls back without moving
//     cursor_fact_id and returns an error wrapping facts.ErrUnknownFactDomainFamily.
//   - Two-sweep completion: hitting EOF (< pageSize rows) with sweep_rows_updated > 0
//     resets cursor_fact_id=” and sweep_rows_updated=0, increments sweep_number,
//     and returns SweepComplete=true, Ready=false so a second verification sweep
//     runs after an idle interval. Only a full sweep ” -> EOF with
//     sweep_rows_updated == 0 stamps fact_records_domain_family_v1.
func RunFactRecordsDomainFamilyBackfillPass(
	ctx context.Context,
	database db.ExecQueryer,
	opts FactRecordsDomainFamilyBackfillOptions,
) (FactRecordsDomainFamilyBackfillReport, error) {
	if database == nil {
		return FactRecordsDomainFamilyBackfillReport{}, fmt.Errorf("fact_records.domain_family backfill requires a database")
	}
	if opts.BatchesPerPass <= 0 {
		opts.BatchesPerPass = DefaultFactRecordsDomainFamilyBackfillBatchesPerPass
	}
	if opts.PageSize <= 0 {
		opts.PageSize = DefaultFactRecordsDomainFamilyBackfillPageSize
	}
	if opts.PassBudget <= 0 {
		opts.PassBudget = DefaultFactRecordsDomainFamilyBackfillPassBudget
	}

	ready, err := FactRecordsDomainFamilyReady(ctx, database)
	if err != nil {
		return FactRecordsDomainFamilyBackfillReport{}, err
	}
	if ready {
		return FactRecordsDomainFamilyBackfillReport{
			Ready:        true,
			AlreadyReady: true,
		}, nil
	}

	beginner, ok := database.(db.Beginner)
	if !ok {
		return FactRecordsDomainFamilyBackfillReport{}, fmt.Errorf("fact_records.domain_family backfill requires a transaction beginner")
	}

	var report FactRecordsDomainFamilyBackfillReport
	deadline := time.Now().Add(opts.PassBudget)

	for report.BatchesRun < opts.BatchesPerPass && time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		done, err := runFactRecordsDomainFamilyBatch(ctx, beginner, opts.PageSize, &report)
		if err != nil {
			return report, err
		}
		if done {
			break
		}
	}
	return report, nil
}

func runFactRecordsDomainFamilyBatch(
	ctx context.Context,
	beginner db.Beginner,
	pageSize int,
	report *FactRecordsDomainFamilyBackfillReport,
) (bool, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin fact_records.domain_family backfill batch: %w", err)
	}

	cursorFactID, sweepRowsUpdated, sweepNumber, err := loadAndLockDomainFamilyProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, err
	}

	batch, err := selectFactRecordsDomainFamilyBatch(ctx, tx, cursorFactID, pageSize)
	if err != nil {
		_ = tx.Rollback()
		return false, err
	}

	factIDs, factKinds, families, err := mapFactRecordsDomainFamilyBatch(batch)
	if err != nil {
		_ = tx.Rollback()
		return false, err
	}

	var updated int64
	if len(batch) > 0 {
		updated, err = applyFactRecordsDomainFamilyBatch(ctx, tx, factIDs, factKinds, families)
		if err != nil {
			_ = tx.Rollback()
			return false, err
		}
	}

	// Track observed NULL candidates (not just RowsAffected) so a row skipped
	// by a concurrent fact_kind rewrite can never let a sweep stamp ready.
	nextSweepRows := sweepRowsUpdated + int64(len(batch))
	if len(batch) < pageSize {
		return finishDomainFamilySweep(ctx, tx, nextSweepRows, sweepNumber, updated, report)
	}

	nextCursor := batch[len(batch)-1].factID
	if err := saveDomainFamilyProgress(ctx, tx, nextCursor, nextSweepRows, sweepNumber); err != nil {
		_ = tx.Rollback()
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit fact_records.domain_family backfill batch: %w", err)
	}

	report.RowsUpdated += updated
	report.BatchesRun++
	report.CursorFactID = nextCursor
	report.SweepNumber = sweepNumber
	return false, nil
}

func loadAndLockDomainFamilyProgress(ctx context.Context, tx db.Transaction) (string, int64, int, error) {
	if _, err := tx.ExecContext(ctx, seedFactRecordsDomainFamilyProgressSQL, FactRecordsDomainFamilyBackfillMarker); err != nil {
		return "", 0, 0, fmt.Errorf("seed fact_records_domain_family_backfill_progress: %w", err)
	}
	rows, err := tx.QueryContext(ctx, lockFactRecordsDomainFamilyProgressSQL, FactRecordsDomainFamilyBackfillMarker)
	if err != nil {
		return "", 0, 0, fmt.Errorf("lock fact_records_domain_family_backfill_progress: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", 0, 0, fmt.Errorf("lock fact_records_domain_family_backfill_progress: %w", err)
		}
		return "", 0, 0, fmt.Errorf("lock fact_records_domain_family_backfill_progress: missing progress row")
	}
	var (
		cursor           string
		sweepRowsUpdated int64
		sweepNumber      int
	)
	if err := rows.Scan(&cursor, &sweepRowsUpdated, &sweepNumber); err != nil {
		return "", 0, 0, fmt.Errorf("scan fact_records_domain_family_backfill_progress: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", 0, 0, fmt.Errorf("iterate fact_records_domain_family_backfill_progress: %w", err)
	}
	return cursor, sweepRowsUpdated, sweepNumber, nil
}

func selectFactRecordsDomainFamilyBatch(
	ctx context.Context,
	tx db.Transaction,
	cursorFactID string,
	pageSize int,
) ([]factDomainFamilyRow, error) {
	rows, err := tx.QueryContext(ctx, selectFactRecordsDomainFamilyBatchSQL, cursorFactID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("select fact_records domain_family batch: %w", err)
	}
	defer func() { _ = rows.Close() }()

	batch := make([]factDomainFamilyRow, 0, pageSize)
	for rows.Next() {
		var row factDomainFamilyRow
		if err := rows.Scan(&row.factID, &row.factKind); err != nil {
			return nil, fmt.Errorf("scan fact_records domain_family batch: %w", err)
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fact_records domain_family batch: %w", err)
	}
	return batch, nil
}

func mapFactRecordsDomainFamilyBatch(batch []factDomainFamilyRow) ([]string, []string, []string, error) {
	if len(batch) == 0 {
		return nil, nil, nil, nil
	}
	factIDs := make([]string, len(batch))
	factKinds := make([]string, len(batch))
	families := make([]string, len(batch))
	for i, row := range batch {
		family, err := facts.DomainFamilyForFactKind(row.factKind)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("resolve domain_family for fact_id %q (fact_kind %q): %w", row.factID, row.factKind, err)
		}
		factIDs[i] = row.factID
		factKinds[i] = row.factKind
		families[i] = family
	}
	return factIDs, factKinds, families, nil
}

func applyFactRecordsDomainFamilyBatch(
	ctx context.Context,
	tx db.Transaction,
	factIDs, factKinds, families []string,
) (int64, error) {
	res, err := tx.ExecContext(
		ctx,
		updateFactRecordsDomainFamilyBatchSQL,
		array.StringArray(factIDs),
		array.StringArray(factKinds),
		array.StringArray(families),
	)
	if err != nil {
		return 0, fmt.Errorf("update fact_records domain_family batch: %w", err)
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count updated fact_records domain_family rows: %w", err)
	}
	return updated, nil
}

func finishDomainFamilySweep(
	ctx context.Context,
	tx db.Transaction,
	nextSweepRows int64,
	sweepNumber int,
	updated int64,
	report *FactRecordsDomainFamilyBackfillReport,
) (bool, error) {
	if nextSweepRows > 0 {
		nextSweep := sweepNumber + 1
		if err := saveDomainFamilyProgress(ctx, tx, "", 0, nextSweep); err != nil {
			_ = tx.Rollback()
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit fact_records.domain_family sweep reset: %w", err)
		}
		report.RowsUpdated += updated
		report.BatchesRun++
		report.SweepComplete = true
		report.Ready = false
		report.CursorFactID = ""
		report.SweepNumber = nextSweep
		return true, nil
	}

	if err := saveDomainFamilyProgress(ctx, tx, "", 0, sweepNumber); err != nil {
		_ = tx.Rollback()
		return false, err
	}
	// Readiness assumes all fact_records writers are already dual-writing
	// domain_family (#11944 Stage 2B PR2a) so no concurrent NULLs land behind
	// the final sweep frontier; the Stage 2B cutover migration still re-verifies
	// zero NULL domain_family rows as the enforcing gate before partitioning.
	if _, err := tx.ExecContext(
		ctx,
		markFactRecordsDomainFamilyReadySQL,
		FactRecordsDomainFamilyBackfillMarker,
		FactRecordsDomainFamilyContractVersion,
	); err != nil {
		_ = tx.Rollback()
		return false, fmt.Errorf("mark fact_records_domain_family_backfill_markers ready: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit fact_records.domain_family ready marker: %w", err)
	}
	report.RowsUpdated += updated
	report.BatchesRun++
	report.SweepComplete = true
	report.Ready = true
	report.MarkedReady = true
	report.CursorFactID = ""
	report.SweepNumber = sweepNumber
	return true, nil
}

func saveDomainFamilyProgress(
	ctx context.Context,
	tx db.Transaction,
	cursorFactID string,
	sweepRowsUpdated int64,
	sweepNumber int,
) error {
	if _, err := tx.ExecContext(
		ctx,
		updateFactRecordsDomainFamilyProgressSQL,
		FactRecordsDomainFamilyBackfillMarker,
		cursorFactID,
		sweepRowsUpdated,
		sweepNumber,
	); err != nil {
		return fmt.Errorf("update fact_records_domain_family_backfill_progress: %w", err)
	}
	return nil
}
