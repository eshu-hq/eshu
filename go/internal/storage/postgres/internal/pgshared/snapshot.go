// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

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
	// PrimaryCurrentWALLSNQuery resolves the minimum standby replay LSN in
	// O(1) with zero table scans and zero buffer hits (#11938). Multi-scope
	// reads (FindHolderScopes, FindHolderScopesByKeyRange, and multi-scope
	// ListActiveSupplyChainImpactFactsWithStats) have no single
	// generation_id, so they fence on pg_current_wal_lsn() on primary, which
	// is strictly >= every committed generation activation (and covers
	// legacy NULL rows).
	PrimaryCurrentWALLSNQuery = `SELECT pg_current_wal_lsn()::text`

	// ScopeGenerationCommittedLSNQuery resolves the fencing LSN for a single
	// scope generation via a 1-row primary-key lookup on scope_generations
	// (#11938). Single-generation reads (such as FoldPythonReachabilityFiles)
	// fence on the target generation's committed_lsn rather than the
	// primary's current WAL tip so unrelated primary WAL traffic cannot
	// stall standby hits. Legacy or unactivated rows with NULL committed_lsn
	// fall back to pg_current_wal_lsn() inline.
	ScopeGenerationCommittedLSNQuery = `
SELECT COALESCE(committed_lsn, pg_current_wal_lsn())::text
FROM scope_generations
WHERE generation_id = $1
  AND ($2 = '' OR scope_id = $2)
`

	// SetBoundedReadTimeoutQuery narrows statement_timeout without widening
	// an already-lower transaction timeout (such as the <=15s standby cap
	// set by ReadAtOrAfterLSN, #11938).
	SetBoundedReadTimeoutQuery = `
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

func scanOptionalSingleText(ctx context.Context, queryer db.Queryer, query string, args ...any) (string, bool, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", false, err
		}
		return "", false, nil
	}
	var value sql.NullString
	if err := rows.Scan(&value); err != nil {
		return "", false, err
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return strings.TrimSpace(value.String), true, nil
}

func scanSingleText(ctx context.Context, queryer db.Queryer, query string, args ...any) (string, error) {
	value, _, err := scanOptionalSingleText(ctx, queryer, query, args...)
	return value, err
}

// ResolveCurrentPrimaryWALMinLSN captures the primary's current WAL LSN for
// multi-scope reads (FindHolderScopes, FindHolderScopesByKeyRange, and
// multi-scope ListActiveSupplyChainImpactFactsWithStats) that span multiple
// active generations and therefore have no single generation_id to fence on.
func ResolveCurrentPrimaryWALMinLSN(ctx context.Context, database db.Queryer) (string, error) {
	lsn, err := scanSingleText(ctx, database, PrimaryCurrentWALLSNQuery)
	if err != nil {
		return "", fmt.Errorf("resolve current primary WAL minimum LSN: %w", err)
	}
	return lsn, nil
}

// ResolveScopeGenerationCommittedLSN resolves the minimum standby replay LSN
// for a single-generation read via a 1-row primary-key lookup on
// scope_generations.committed_lsn (avoiding stalls on unrelated primary
// WAL). When generationID is empty or no matching row exists, it falls back
// to ResolveCurrentPrimaryWALMinLSN.
func ResolveScopeGenerationCommittedLSN(ctx context.Context, database db.Queryer, scopeID, generationID string) (string, error) {
	generationID = strings.TrimSpace(generationID)
	scopeID = strings.TrimSpace(scopeID)
	if generationID != "" {
		lsn, found, err := scanOptionalSingleText(ctx, database, ScopeGenerationCommittedLSNQuery, generationID, scopeID)
		if err != nil {
			return "", fmt.Errorf("resolve scope generation minimum LSN: %w", err)
		}
		if found && lsn != "" {
			return lsn, nil
		}
	}
	lsn, err := ResolveCurrentPrimaryWALMinLSN(ctx, database)
	if err != nil {
		return "", fmt.Errorf("resolve scope generation minimum LSN: %w", err)
	}
	return lsn, nil
}

// CapturePrimaryWALLSN reads the primary's current WAL LSN, either directly
// from database or through a short transaction on beginner when no plain
// query handle is available. Exactly one of the two handles must be present.
func CapturePrimaryWALLSN(ctx context.Context, database db.Queryer, beginner db.Beginner) (string, error) {
	if database != nil {
		lsn, err := scanSingleText(ctx, database, PrimaryCurrentWALLSNQuery)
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
	lsn, err := scanSingleText(ctx, tx, PrimaryCurrentWALLSNQuery)
	if err != nil {
		return "", fmt.Errorf("capture primary WAL LSN: %w", err)
	}
	return lsn, nil
}

// SetBoundedReadTimeout narrows the session statement_timeout to at most
// timeout (minimum 1ms), never widening an already-lower transaction
// timeout.
func SetBoundedReadTimeout(ctx context.Context, queryer db.Queryer, timeout time.Duration) error {
	ms := max(int64(1), timeout.Milliseconds())
	rows, err := queryer.QueryContext(ctx, SetBoundedReadTimeoutQuery, fmt.Sprintf("%dms", ms), ms)
	if err != nil {
		return err
	}
	return rows.Close()
}

// QueryScopeIDsRaw runs a single-column scope-id query and returns the raw
// ids in row order, without deduplication or sorting.
func QueryScopeIDsRaw(ctx context.Context, queryer db.Queryer, query string, args ...any) ([]string, error) {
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

// WithLSNFencedOrRepeatableRead runs load on an LSN-fenced standby read when
// lsnReader is set, resolving the fence through resolveLSN first, and falls
// back to a primary read-only repeatable-read transaction otherwise.
func WithLSNFencedOrRepeatableRead(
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
	return WithReadOnlyRepeatableRead(ctx, database, func(queryer db.Queryer) error {
		return load(ctx, queryer)
	})
}

// WithReadOnlyRepeatableRead runs load inside one read-only repeatable-read
// transaction, committing on success and rolling back on any failure. The
// database handle must implement db.ReadOnlyRepeatableReadBeginner.
func WithReadOnlyRepeatableRead(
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

type execQueryerUnwrapper interface {
	UnwrapExecQueryer() db.ExecQueryer
}

// DatabaseSupportsReadOnlyRepeatableRead reports whether database (or the
// inner handle returned through UnwrapExecQueryer, such as *InstrumentedDB)
// supports read-only repeatable-read snapshot transactions.
func DatabaseSupportsReadOnlyRepeatableRead(database db.ExecQueryer) bool {
	if unwrapper, ok := database.(execQueryerUnwrapper); ok {
		return DatabaseSupportsReadOnlyRepeatableRead(unwrapper.UnwrapExecQueryer())
	}
	_, ok := database.(db.ReadOnlyRepeatableReadBeginner)
	return ok
}
