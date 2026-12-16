// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package family

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// MarkerName names the completion marker shared with the PR2b backfill.
	MarkerName = "fact_records_domain_family_v1"

	// ContractVersion versions the marker row written upon completion.
	ContractVersion = 1

	// DefaultBatchesPerPass bounds how many non-empty update batches one pass commits.
	DefaultBatchesPerPass = 25

	// DefaultPageSize bounds rows updated per short transaction.
	DefaultPageSize = 1000

	// DefaultBlocksPerBatch bounds sequential 8KB heap blocks scanned per step (4 MB).
	DefaultBlocksPerBatch int64 = 512

	// DefaultMaxEmptyRangesPerPass bounds empty block ranges skipped in one pass
	// (~1 GB at 512 blocks/range) while PassBudget bounds total wall time.
	DefaultMaxEmptyRangesPerPass = 256

	// DefaultPassBudget bounds wall time spent in one leadership pass.
	DefaultPassBudget = time.Minute

	ctidCursorPrefix = "ctid:"
	ctidStart        = "(0,0)"
)

// Options configures one bounded pass of RunPass.
type Options struct {
	BatchesPerPass        int
	PageSize              int
	BlocksPerBatch        int64
	MaxEmptyRangesPerPass int
	PassBudget            time.Duration
}

// Report summarizes one bounded sequential ctid backfill pass.
type Report struct {
	RowsUpdated        int64
	BatchesRun         int
	EmptyRangesSkipped int
	SweepComplete      bool
	Ready              bool
	AlreadyReady       bool
	MarkedReady        bool
	Cursor             string
	SweepNumber        int
}

type ctidRow struct {
	ctid     string
	factID   string
	factKind string
}

// RunPass executes one bounded resumable sequential physical-block (ctid) pass
// backfilling NULL fact_records.domain_family rows (#11944, #12911).
func RunPass(ctx context.Context, database db.ExecQueryer, opts Options) (Report, error) {
	if database == nil {
		return Report{}, fmt.Errorf("fact_records.domain_family ctid backfill requires a database")
	}
	opts = opts.withDefaults()

	ready, err := IsReady(ctx, database)
	if err != nil {
		return Report{}, err
	}
	if ready {
		return Report{Ready: true, AlreadyReady: true}, nil
	}

	beginner, ok := database.(db.Beginner)
	if !ok {
		return Report{}, fmt.Errorf("fact_records.domain_family ctid backfill requires a transaction beginner")
	}

	relkind, totalBlocks, err := readRelationShape(ctx, database)
	if err != nil {
		return Report{}, err
	}
	if relkind == "p" || totalBlocks == 0 {
		return finishPartitionedOrEmpty(ctx, beginner)
	}

	var report Report
	deadline := time.Now().Add(opts.PassBudget)
	for report.BatchesRun < opts.BatchesPerPass &&
		report.EmptyRangesSkipped < opts.MaxEmptyRangesPerPass &&
		time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		done, newTotal, err := runStep(ctx, beginner, opts, totalBlocks, &report)
		if err != nil {
			return report, err
		}
		totalBlocks = newTotal
		if done {
			break
		}
	}
	return report, nil
}

func (o Options) withDefaults() Options {
	if o.BatchesPerPass <= 0 {
		o.BatchesPerPass = DefaultBatchesPerPass
	}
	if o.PageSize <= 0 {
		o.PageSize = DefaultPageSize
	}
	if o.BlocksPerBatch <= 0 {
		o.BlocksPerBatch = DefaultBlocksPerBatch
	}
	if o.MaxEmptyRangesPerPass <= 0 {
		o.MaxEmptyRangesPerPass = DefaultMaxEmptyRangesPerPass
	}
	if o.PassBudget <= 0 {
		o.PassBudget = DefaultPassBudget
	}
	return o
}

// IsReady reports whether the fact_records_domain_family_v1 completion marker
// has been stamped.
func IsReady(ctx context.Context, q db.Queryer) (bool, error) {
	if q == nil {
		return false, fmt.Errorf("fact_records.domain_family readiness probe requires a queryer")
	}
	rows, err := q.QueryContext(ctx, readySQL, MarkerName)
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

func readRelationShape(ctx context.Context, q db.Queryer) (string, int64, error) {
	rows, err := q.QueryContext(ctx, relationShapeSQL)
	if err != nil {
		return "", 0, fmt.Errorf("read fact_records relation shape: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", 0, fmt.Errorf("read fact_records relation shape: %w", err)
		}
		return "", 0, fmt.Errorf("read fact_records relation shape: missing fact_records relation")
	}
	var (
		relkind     string
		totalBlocks int64
	)
	if err := rows.Scan(&relkind, &totalBlocks); err != nil {
		return "", 0, fmt.Errorf("scan fact_records relation shape: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", 0, fmt.Errorf("iterate fact_records relation shape: %w", err)
	}
	return relkind, totalBlocks, nil
}

func finishPartitionedOrEmpty(ctx context.Context, beginner db.Beginner) (Report, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("begin fact_records.domain_family ctid empty finish: %w", err)
	}
	_, sweepRowsUpdated, sweepNumber, err := loadAndLockProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return Report{}, err
	}
	var report Report
	if _, err := finishSweep(ctx, tx, sweepRowsUpdated, sweepNumber, 0, &report); err != nil {
		return Report{}, err
	}
	return report, nil
}

func runStep(
	ctx context.Context,
	beginner db.Beginner,
	opts Options,
	totalBlocks int64,
	report *Report,
) (bool, int64, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, totalBlocks, fmt.Errorf("begin fact_records.domain_family ctid batch: %w", err)
	}

	rawCursor, sweepRowsUpdated, sweepNumber, err := loadAndLockProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, totalBlocks, err
	}

	cursorTID, startBlock := parseCTIDCursor(rawCursor)
	endBlock := startBlock + opts.BlocksPerBatch
	if endBlock >= totalBlocks {
		_, refreshed, shapeErr := readRelationShape(ctx, tx)
		if shapeErr != nil {
			_ = tx.Rollback()
			return false, totalBlocks, shapeErr
		}
		if refreshed > totalBlocks {
			totalBlocks = refreshed
		}
	}

	batch, err := selectBatch(ctx, tx, cursorTID, endBlock, opts.PageSize)
	if err != nil {
		_ = tx.Rollback()
		return false, totalBlocks, err
	}

	ctids, factIDs, factKinds, families, err := mapBatch(batch)
	if err != nil {
		_ = tx.Rollback()
		return false, totalBlocks, err
	}

	var updated int64
	if len(batch) > 0 {
		updated, err = applyBatch(ctx, tx, ctids, factIDs, factKinds, families)
		if err != nil {
			_ = tx.Rollback()
			return false, totalBlocks, err
		}
	}

	nextSweepRows := sweepRowsUpdated + int64(len(batch))
	if len(batch) < opts.PageSize && endBlock >= totalBlocks {
		done, err := finishSweep(ctx, tx, nextSweepRows, sweepNumber, updated, report)
		return done, totalBlocks, err
	}

	var nextCursor string
	if len(batch) == opts.PageSize {
		nextCursor = ctidCursorPrefix + batch[len(batch)-1].ctid
	} else {
		nextCursor = fmt.Sprintf("%s(%d,0)", ctidCursorPrefix, endBlock)
	}
	if err := saveProgress(ctx, tx, nextCursor, nextSweepRows, sweepNumber); err != nil {
		_ = tx.Rollback()
		return false, totalBlocks, err
	}
	if err := tx.Commit(); err != nil {
		return false, totalBlocks, fmt.Errorf("commit fact_records.domain_family ctid batch: %w", err)
	}

	report.RowsUpdated += updated
	if len(batch) > 0 {
		report.BatchesRun++
	} else {
		report.EmptyRangesSkipped++
	}
	report.Cursor = nextCursor
	report.SweepNumber = sweepNumber
	return false, totalBlocks, nil
}

func loadAndLockProgress(ctx context.Context, tx db.Transaction) (string, int64, int, error) {
	if _, err := tx.ExecContext(ctx, seedProgressSQL, MarkerName); err != nil {
		return "", 0, 0, fmt.Errorf("seed fact_records_domain_family_backfill_progress: %w", err)
	}
	rows, err := tx.QueryContext(ctx, lockProgressSQL, MarkerName)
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

func selectBatch(ctx context.Context, tx db.Transaction, cursorTID string, endBlock int64, pageSize int) ([]ctidRow, error) {
	rows, err := tx.QueryContext(ctx, selectCTIDBatchSQL, cursorTID, endBlock, pageSize)
	if err != nil {
		return nil, fmt.Errorf("select fact_records domain_family ctid batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	batch := make([]ctidRow, 0, pageSize)
	for rows.Next() {
		var r ctidRow
		if err := rows.Scan(&r.ctid, &r.factID, &r.factKind); err != nil {
			return nil, fmt.Errorf("scan fact_records domain_family ctid batch: %w", err)
		}
		batch = append(batch, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fact_records domain_family ctid batch: %w", err)
	}
	return batch, nil
}

func mapBatch(batch []ctidRow) ([]string, []string, []string, []string, error) {
	if len(batch) == 0 {
		return nil, nil, nil, nil, nil
	}
	ctids := make([]string, len(batch))
	factIDs := make([]string, len(batch))
	factKinds := make([]string, len(batch))
	families := make([]string, len(batch))
	for i, row := range batch {
		family, err := facts.DomainFamilyForFactKind(row.factKind)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("resolve domain_family for fact_id %q (fact_kind %q): %w", row.factID, row.factKind, err)
		}
		ctids[i] = row.ctid
		factIDs[i] = row.factID
		factKinds[i] = row.factKind
		families[i] = family
	}
	return ctids, factIDs, factKinds, families, nil
}

func applyBatch(ctx context.Context, tx db.Transaction, ctids, factIDs, factKinds, families []string) (int64, error) {
	res, err := tx.ExecContext(
		ctx,
		updateCTIDBatchSQL,
		array.StringArray(ctids),
		array.StringArray(factIDs),
		array.StringArray(factKinds),
		array.StringArray(families),
	)
	if err != nil {
		return 0, fmt.Errorf("update fact_records domain_family ctid batch: %w", err)
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count updated fact_records domain_family ctid rows: %w", err)
	}
	return updated, nil
}

func finishSweep(
	ctx context.Context,
	tx db.Transaction,
	nextSweepRows int64,
	sweepNumber int,
	updated int64,
	report *Report,
) (bool, error) {
	resetCursor := ctidCursorPrefix + ctidStart
	if nextSweepRows > 0 {
		nextSweep := sweepNumber + 1
		if err := saveProgress(ctx, tx, resetCursor, 0, nextSweep); err != nil {
			_ = tx.Rollback()
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit fact_records.domain_family ctid sweep reset: %w", err)
		}
		report.RowsUpdated += updated
		report.BatchesRun++
		report.SweepComplete = true
		report.Ready = false
		report.Cursor = resetCursor
		report.SweepNumber = nextSweep
		return true, nil
	}

	if err := saveProgress(ctx, tx, resetCursor, 0, sweepNumber); err != nil {
		_ = tx.Rollback()
		return false, err
	}
	if _, err := tx.ExecContext(ctx, markReadySQL, MarkerName, ContractVersion); err != nil {
		_ = tx.Rollback()
		return false, fmt.Errorf("mark fact_records_domain_family_backfill_markers ready: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit fact_records.domain_family ctid ready marker: %w", err)
	}
	report.RowsUpdated += updated
	report.BatchesRun++
	report.SweepComplete = true
	report.Ready = true
	report.MarkedReady = true
	report.Cursor = resetCursor
	report.SweepNumber = sweepNumber
	return true, nil
}

func saveProgress(ctx context.Context, tx db.Transaction, cursor string, sweepRowsUpdated int64, sweepNumber int) error {
	if _, err := tx.ExecContext(ctx, updateProgressSQL, MarkerName, cursor, sweepRowsUpdated, sweepNumber); err != nil {
		return fmt.Errorf("update fact_records_domain_family_backfill_progress: %w", err)
	}
	return nil
}
