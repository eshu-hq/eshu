// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// upsertBatchSize bounds one UNNEST upsert or tombstone delete statement's
// row count.
const upsertBatchSize = 500

// ErrTransactionRequired reports a Store built over a database that cannot
// open a transaction. The lock, upserts, deletions, and prune must commit
// atomically, so the store refuses to run them one statement at a time.
var ErrTransactionRequired = errors.New("supply-chain read model store requires a transactional database")

// lockScopeSQL serializes every writer of one (lock key, scope). Each writer
// takes exactly one lock per transaction, so writers cannot form a lock-order
// cycle. hashtextextended, never md5(), keeps the key a stable bigint.
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1 || '|' || $2, 0))`

// activeGenerationSQL reads the scope's active generation inside the scope
// lock. A write whose generation is no longer active is stale and is skipped
// whole, closing the window between the reducer's freshness check and the
// write in which a late retry could otherwise regress rows a newer
// generation wrote.
const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

// Store persists the #12257 supply-chain read models.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// scopeTx runs body inside one transaction that holds the (lockKey, scope)
// advisory lock. It returns superseded=true, without calling body, when the
// scope's active generation is set and differs from generationID.
func (s *Store) scopeTx(
	ctx context.Context,
	summary, lockKey, scopeID, generationID string,
	body func(context.Context, db.ExecQueryer) error,
) (superseded bool, err error) {
	if s == nil || s.DB == nil {
		return false, fmt.Errorf("supply-chain read model store database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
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

// activeGeneration returns the scope's recorded active generation, or ""
// when none is recorded or no scope row exists (the scope_id foreign key then
// rejects the write).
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

// execUpserts writes rows in bounded batches and returns rows changed.
func execUpserts(ctx context.Context, exec db.Executor, spec tableSpec, rows [][]string) (int64, error) {
	var total int64
	query := spec.upsertSQL()
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		res, err := exec.ExecContext(ctx, query, textColumns(len(spec.columns), rows[start:end])...)
		if err != nil {
			return 0, fmt.Errorf("upsert %s batch (%d rows): %w", spec.table, end-start, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("read %s upsert row count: %w", spec.table, err)
		}
		total += affected
	}
	return total, nil
}

// execDeletes applies tombstone deletions in batches of upsertBatchSize, so
// a large deletion wave never binds one unbounded UNNEST array. rows hold
// the non-scope key values, then the fence cells (generation_id, fencing
// token, observed_at; see fenceCells), per deletion. Every batch runs in the
// caller's transaction, so the wave still commits or rolls back whole.
func execDeletes(ctx context.Context, exec db.Executor, spec tableSpec, scopeID string, rows [][]string) (int64, error) {
	width := len(spec.keys) - 1 + 3
	query := spec.deleteSQL()
	var total int64
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		args := append([]any{scopeID}, textColumns(width, rows[start:end])...)
		res, err := exec.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("delete tombstoned %s batch (%d rows): %w", spec.table, end-start, err)
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("read %s tombstone row count: %w", spec.table, err)
		}
		total += deleted
	}
	return total, nil
}

func stringArray(values []string) array.StringArray { return array.StringArray(values) }

// requireIdentity validates the write's scope and generation identity.
func requireIdentity(table, scopeID, generationID string) error {
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" {
		return fmt.Errorf("%s write requires scope_id and generation_id", table)
	}
	return nil
}

// requireFence validates one row's fence: observed_at orders same-token
// writes, so a zero value would make every later write win and every
// earlier one lose arbitrarily.
func requireFence(table, key string, f Fence) error {
	if f.ObservedAt.IsZero() {
		return fmt.Errorf("%s row %q requires observed_at", table, key)
	}
	return nil
}
