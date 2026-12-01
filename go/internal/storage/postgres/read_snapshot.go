// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// activeGenerationsMinLSNQuery resolves the minimum standby replay LSN for
	// cross-scope active-generation reads (#11938). Taking GREATEST with
	// pg_current_wal_lsn() covers both legacy NULL committed_lsn rows and any
	// generation whose activation transaction committed just after its in-tx
	// committed_lsn stamp, while still honoring any committed_lsn recorded on
	// active scope_generations.
	activeGenerationsMinLSNQuery = `
SELECT GREATEST(
    COALESCE(MAX(committed_lsn), '0/0'::pg_lsn),
    pg_current_wal_lsn()
)::text
FROM scope_generations
WHERE status = 'active'
`

	// scopeGenerationMinLSNQuery resolves the minimum standby replay LSN for a
	// single scope generation read (#11938).
	scopeGenerationMinLSNQuery = `
SELECT GREATEST(
    COALESCE((
        SELECT committed_lsn
        FROM scope_generations
        WHERE scope_id = $1
          AND generation_id = $2
    ), '0/0'::pg_lsn),
    pg_current_wal_lsn()
)::text
`

	primaryCurrentWALLSNQuery = `SELECT pg_current_wal_lsn()::text`

	// setBoundedReadTimeoutQuery narrows statement_timeout without widening an
	// already-lower transaction timeout (such as the <=15s standby cap set by
	// ReadAtOrAfterLSN, #11938).
	setBoundedReadTimeoutQuery = `
SELECT set_config(
    'statement_timeout',
    CASE
        WHEN current_setting('statement_timeout') = '0' THEN $1
        ELSE LEAST(
            (EXTRACT(EPOCH FROM current_setting('statement_timeout')::interval) * 1000)::bigint,
            $2::bigint
        )::text || 'ms'
    END,
    true
)
`
)

func scanSingleText(ctx context.Context, queryer db.Queryer, query string, args ...any) (string, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", nil
	}
	var value sql.NullString
	if err := rows.Scan(&value); err != nil {
		return "", err
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.TrimSpace(value.String), nil
}

func resolveActiveGenerationsMinLSN(ctx context.Context, database db.Queryer) (string, error) {
	lsn, err := scanSingleText(ctx, database, activeGenerationsMinLSNQuery)
	if err != nil {
		return "", fmt.Errorf("resolve active generations minimum LSN: %w", err)
	}
	return lsn, nil
}

func resolveScopeGenerationMinLSN(ctx context.Context, database db.Queryer, scopeID, generationID string) (string, error) {
	lsn, err := scanSingleText(ctx, database, scopeGenerationMinLSNQuery, scopeID, generationID)
	if err != nil {
		return "", fmt.Errorf("resolve scope generation minimum LSN: %w", err)
	}
	return lsn, nil
}

func capturePrimaryWALLSN(ctx context.Context, database db.Queryer, beginner db.Beginner) (string, error) {
	if database != nil {
		lsn, err := scanSingleText(ctx, database, primaryCurrentWALLSNQuery)
		if err != nil {
			return "", fmt.Errorf("capture primary WAL LSN: %w", err)
		}
		return lsn, nil
	}
	if beginner == nil {
		return "", errors.New("primary database or beginner is required to capture WAL LSN")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin primary WAL LSN capture: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	lsn, err := scanSingleText(ctx, tx, primaryCurrentWALLSNQuery)
	if err != nil {
		return "", fmt.Errorf("capture primary WAL LSN: %w", err)
	}
	return lsn, nil
}

func setBoundedReadTimeout(ctx context.Context, queryer db.Queryer, timeout time.Duration) error {
	ms := max(int64(1), timeout.Milliseconds())
	rows, err := queryer.QueryContext(ctx, setBoundedReadTimeoutQuery, fmt.Sprintf("%dms", ms), ms)
	if err != nil {
		return err
	}
	return rows.Close()
}

func queryScopeIDsRaw(ctx context.Context, queryer db.Queryer, query string, args ...any) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var scopes []string
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, fmt.Errorf("scan supply chain impact fan-out scope: %w", err)
		}
		scopes = append(scopes, scopeID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return scopes, nil
}

func withLSNFencedOrRepeatableRead(
	ctx context.Context,
	database db.ExecQueryer,
	lsnReader db.LSNFencedReader,
	resolveLSN func(context.Context) (string, error),
	load func(context.Context, db.Queryer) error,
) error {
	if lsnReader != nil {
		minLSN, err := resolveLSN(ctx)
		if err != nil {
			return err
		}
		return lsnReader.ReadAtOrAfterLSN(ctx, minLSN, load)
	}
	return withReadOnlyRepeatableRead(ctx, database, func(queryer db.Queryer) error {
		return load(ctx, queryer)
	})
}

func withReadOnlyRepeatableRead(
	ctx context.Context,
	database db.ExecQueryer,
	load func(db.Queryer) error,
) (err error) {
	beginner, ok := database.(db.ReadOnlyRepeatableReadBeginner)
	if !ok {
		return fmt.Errorf("database does not support read-only repeatable-read transactions")
	}
	tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return fmt.Errorf("begin read-only repeatable-read transaction: %w", err)
	}
	if tx == nil {
		return fmt.Errorf("begin read-only repeatable-read transaction: nil transaction")
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback read-only repeatable-read transaction: %w", rollbackErr))
		}
	}()

	if err := load(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit read-only repeatable-read transaction: %w", err)
	}
	committed = true
	return nil
}
