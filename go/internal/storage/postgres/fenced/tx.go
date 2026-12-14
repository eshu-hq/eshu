// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// BatchSize bounds one UNNEST upsert or tombstone delete statement's row
// count.
const BatchSize = 500

// ErrTransactionRequired reports a database that cannot open a transaction.
// The lock, upserts, deletions, and prune must commit atomically, so the
// writer refuses to run them one statement at a time.
var ErrTransactionRequired = errors.New("fenced read model write requires a transactional database")

// lockScopeSQL serializes every writer of one (lock key, scope). Each writer
// takes exactly one lock per transaction, so writers cannot form a lock-order
// cycle. hashtextextended keeps the key a stable bigint.
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1 || '|' || $2, 0))`

// activeGenerationSQL reads the scope's active generation inside the scope
// lock.
const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

// ScopeTx runs body inside one transaction that holds the (lockKey, scope)
// advisory lock. It returns superseded=true, without calling body, when the
// scope's active generation is set and differs from generationID: a write
// whose generation is no longer active is stale and is skipped whole, which
// closes the window between the reducer's freshness check and the write in
// which a late retry could otherwise regress rows a newer generation wrote.
func ScopeTx(
	ctx context.Context,
	database db.ExecQueryer,
	summary, lockKey, scopeID, generationID string,
	body func(context.Context, db.ExecQueryer) error,
) (superseded bool, err error) {
	if database == nil {
		return false, fmt.Errorf("%s read model database is required", lockKey)
	}
	beginner, ok := database.(db.Beginner)
	if !ok {
		return false, ErrTransactionRequired
	}
	txCtx := db.WithQuerySummary(ctx, summary)
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return false, fmt.Errorf("begin %s transaction: %w", lockKey, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(txCtx, lockScopeSQL, lockKey, scopeID); err != nil {
		return false, fmt.Errorf("lock %s scope: %w", lockKey, err)
	}
	active, err := activeGeneration(txCtx, tx, scopeID)
	if err != nil {
		return false, err
	}
	if active != "" && active != generationID {
		return true, nil
	}
	if err := body(txCtx, tx); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit %s transaction: %w", lockKey, err)
	}
	committed = true
	return false, nil
}

func activeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read scope active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate scope active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan scope active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate scope active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

// ExecUpserts writes rows (one text cell per column, in Table.Columns order)
// in bounded batches and returns the rows the fence admitted.
func ExecUpserts(ctx context.Context, exec db.Executor, table Table, rows [][]string) (int64, error) {
	var total int64
	query := table.UpsertSQL()
	for start := 0; start < len(rows); start += BatchSize {
		end := min(start+BatchSize, len(rows))
		res, err := exec.ExecContext(ctx, query, TextColumns(len(table.Columns), rows[start:end])...)
		if err != nil {
			return 0, fmt.Errorf("upsert %s batch (%d rows): %w", table.Name, end-start, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("read %s upsert row count: %w", table.Name, err)
		}
		total += affected
	}
	return total, nil
}

// ExecDeletes applies fenced tombstone deletions in batches of BatchSize.
// Each row holds the non-scope key values, then the three fence cells
// (see [Fence.Cells]).
func ExecDeletes(ctx context.Context, exec db.Executor, table Table, scopeID string, rows [][]string) (int64, error) {
	width := table.KeyWidth() + 3
	query := table.DeleteSQL()
	var total int64
	for start := 0; start < len(rows); start += BatchSize {
		end := min(start+BatchSize, len(rows))
		args := append([]any{scopeID}, TextColumns(width, rows[start:end])...)
		res, err := exec.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("delete tombstoned %s batch (%d rows): %w", table.Name, end-start, err)
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("read %s tombstone row count: %w", table.Name, err)
		}
		total += deleted
	}
	return total, nil
}

// TextColumns turns rows of per-column string values into the parallel
// text[] arguments the batched statements expect.
func TextColumns(width int, rows [][]string) []any {
	cols := make([][]string, width)
	for c := range cols {
		cols[c] = make([]string, len(rows))
	}
	for r, row := range rows {
		for c, v := range row {
			cols[c][r] = v
		}
	}
	args := make([]any, width)
	for c := range cols {
		args[c] = array.StringArray(cols[c])
	}
	return args
}

// RequireIdentity validates a write's scope and generation identity.
func RequireIdentity(table, scopeID, generationID string) error {
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" {
		return fmt.Errorf("%s write requires scope_id and generation_id", table)
	}
	return nil
}

// RequireFence validates one row's fence: observed_at orders same-token
// writes, so a zero value would make every later write win and every
// earlier one lose arbitrarily.
func RequireFence(table, key string, f Fence) error {
	if f.ObservedAt.IsZero() {
		return fmt.Errorf("%s row %q requires observed_at", table, key)
	}
	return nil
}
