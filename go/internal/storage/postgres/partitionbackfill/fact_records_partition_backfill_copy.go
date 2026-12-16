// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	selectPartitionCopyIDsSQL = `
SELECT fact_id
FROM fact_records
WHERE fact_id > $1
ORDER BY fact_id ASC
LIMIT $2
`
	updatePartitionProgressCopySQL = `
UPDATE fact_records_partition_backfill_progress
SET cursor_fact_id = $2,
    rows_copied = rows_copied + $3,
    updated_at = NOW()
WHERE marker_name = $1
`
	advancePartitionProgressPhaseSQL = `
UPDATE fact_records_partition_backfill_progress
SET phase = $2,
    cursor_fact_id = '',
    updated_at = NOW()
WHERE marker_name = $1
`
)

// partitionFactColumns lists the exact 18 fact_records columns in physical
// order (003 + 506 + 515), mirrored by migration 517's shadow parent.
const partitionFactColumns = `fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, source_uri, source_record_id, observed_at, ingested_at, is_tombstone, payload, domain_family`

// runCopyUnit copies one bounded keyset batch of live fact_records rows
// into the shadow parent. The scan takes zero row locks (no FOR SHARE);
// the INSERT skips rows a concurrent pass already copied via
// ON CONFLICT (domain_family, fact_id) DO NOTHING. An exhausted scan flips
// the phase to indexes in the same transaction.
func (r *partitionBackfillRunner) runCopyUnit(ctx context.Context, report *Report) (bool, string, error) {
	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return false, "", fmt.Errorf("begin fact_records partition copy batch: %w", err)
	}
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if progress.phase != factRecordsPartitionPhaseCopy {
		_ = tx.Rollback()
		return false, progress.phase, nil
	}

	ids, err := selectPartitionCopyIDs(ctx, tx, progress.cursorFactID, r.config.BatchSize)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if len(ids) == 0 {
		if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseIndexes); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("advance partition backfill to indexes: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit partition backfill phase advance to indexes: %w", err)
		}
		r.config.Logger.Info("fact_records partition backfill: copy complete, entering indexes",
			"rows_copied", progress.rowsCopied)
		return false, factRecordsPartitionPhaseIndexes, nil
	}

	last := ids[len(ids)-1]
	copied, err := insertPartitionCopyBatch(ctx, tx, r.target, progress.cursorFactID, last)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if _, err := tx.ExecContext(ctx, updatePartitionProgressCopySQL, ReadyMarker, last, copied); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("update fact_records_partition_backfill_progress cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit fact_records partition copy batch: %w", err)
	}
	report.RowsCopied += copied
	report.CursorFactID = last
	return false, factRecordsPartitionPhaseCopy, nil
}

func selectPartitionCopyIDs(ctx context.Context, tx db.Transaction, cursor string, limit int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, selectPartitionCopyIDsSQL, cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("select fact_records copy batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan fact_records copy batch: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fact_records copy batch: %w", err)
	}
	return ids, nil
}

func insertPartitionCopyBatch(ctx context.Context, tx db.Transaction, target partitionShadowTarget, cursor, last string) (int64, error) {
	stmt := `INSERT INTO ` + target.qualifiedParent() + ` (` + partitionFactColumns + `)
SELECT ` + partitionFactColumns + `
FROM fact_records
WHERE fact_id > $1
  AND fact_id <= $2
ON CONFLICT (domain_family, fact_id) DO NOTHING`
	res, err := tx.ExecContext(ctx, stmt, cursor, last)
	if err != nil {
		return 0, fmt.Errorf("insert fact_records partition copy batch: %w", err)
	}
	copied, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count copied fact_records partition rows: %w", err)
	}
	return copied, nil
}
