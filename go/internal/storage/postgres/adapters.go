// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// SQLDB adapts a *sql.DB into the combined storage interface surface.
type SQLDB struct {
	DB *sql.DB
}

var concurrentIndexNamePattern = regexp.MustCompile(`(?is)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+(?:IF\s+NOT\s+EXISTS\s+)?((?:"(?:[^"]|"")+")|[A-Za-z_][A-Za-z0-9_$]*)`)

// QueryContext implements Queryer against a sql.DB.
func (database SQLDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return database.DB.QueryContext(ctx, query, args...)
}

// ExecContext implements Executor against a sql.DB.
func (database SQLDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return database.DB.ExecContext(ctx, query, args...)
}

// Conn returns a single dedicated connection from the underlying pool for
// callers that require session-scoped state such as Postgres advisory locks.
func (database SQLDB) Conn(ctx context.Context) (*sql.Conn, error) {
	if database.DB == nil {
		return nil, fmt.Errorf("postgres SQLDB requires a database handle")
	}
	return database.DB.Conn(ctx)
}

// CopySearchIndexTerms bulk-loads refreshed Eshu search term rows through the
// PostgreSQL COPY protocol. Callers must pass aligned, already ordered slices.
func (database SQLDB) CopySearchIndexTerms(
	ctx context.Context,
	scopeID string,
	generationID string,
	documentIDs []string,
	terms []string,
	termKeys []string,
	frequencies []int,
) (int64, error) {
	return database.copySearchIndexTermsToTable(
		ctx,
		"eshu_search_index_terms",
		scopeID,
		generationID,
		documentIDs,
		terms,
		termKeys,
		frequencies,
	)
}

func (database SQLDB) copySearchIndexTermsToTable(
	ctx context.Context,
	tableName string,
	scopeID string,
	generationID string,
	documentIDs []string,
	terms []string,
	termKeys []string,
	frequencies []int,
) (int64, error) {
	if len(documentIDs) != len(terms) || len(termKeys) != len(terms) || len(frequencies) != len(terms) {
		return 0, fmt.Errorf(
			"copy eshu search index terms requires aligned slices: docs=%d terms=%d keys=%d freqs=%d",
			len(documentIDs),
			len(terms),
			len(termKeys),
			len(frequencies),
		)
	}
	if len(terms) == 0 {
		return 0, nil
	}
	if database.DB == nil {
		return 0, fmt.Errorf("postgres SQLDB requires a database handle")
	}
	conn, err := database.DB.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire search-index term copy connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var copied int64
	if err := conn.Raw(func(driverConn any) error {
		stdlibConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return db.SearchIndexTermCopyUnsupportedError{Driver: fmt.Sprintf("%T", driverConn)}
		}
		var copyErr error
		copied, copyErr = stdlibConn.Conn().CopyFrom(
			ctx,
			pgx.Identifier{tableName},
			[]string{"scope_id", "generation_id", "document_id", "term_key", "term", "term_frequency"},
			pgx.CopyFromSlice(len(terms), func(i int) ([]any, error) {
				return []any{
					scopeID,
					generationID,
					documentIDs[i],
					termKeys[i],
					terms[i],
					frequencies[i],
				}, nil
			}),
		)
		return copyErr
	}); err != nil {
		return copied, fmt.Errorf("copy eshu search index terms: %w", err)
	}
	return copied, nil
}

func (database SQLDB) execContextWithLockTimeout(
	ctx context.Context,
	query string,
	lockTimeout time.Duration,
) (sql.Result, error) {
	if database.DB == nil {
		return nil, fmt.Errorf("postgres SQLDB requires a database handle")
	}
	if lockTimeout <= 0 {
		return database.ExecContext(ctx, query)
	}
	// #7004: a bare CREATE/DROP INDEX CONCURRENTLY statement runs with
	// lock_timeout disabled instead of the caller's bound; see
	// coordination.ConcurrentIndexBuildPlan's doc comment for why that
	// never blocks writers. This unlocked path carries no logger of its
	// own, so RunWithConcurrentIndexBuildLogging reports through
	// slog.Default, the same fallback ApplyBootstrapWithOptions uses.
	effectiveTimeout, concurrentIndexBuild := coordination.ConcurrentIndexBuildPlan(query, lockTimeout)
	return coordination.RunWithConcurrentIndexBuildLogging(ctx, slog.Default(), concurrentIndexBuild, func() (sql.Result, error) {
		conn, err := database.DB.Conn(ctx)
		if err != nil {
			return nil, fmt.Errorf("open schema connection: %w", err)
		}
		closeConn := true
		defer func() {
			if closeConn {
				_ = conn.Close()
			}
		}()

		if _, err := conn.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, false)", coordination.LockTimeoutSetting(effectiveTimeout)); err != nil {
			return nil, fmt.Errorf("set schema lock timeout: %w", err)
		}
		if err := database.dropInvalidConcurrentIndexes(ctx, conn, concurrentIndexNamesForInvalidCleanup(query)); err != nil {
			resetErr := resetSchemaLockTimeout(conn)
			closeErr := conn.Close()
			if closeErr != nil {
				closeErr = fmt.Errorf("close schema connection: %w", closeErr)
			}
			closeConn = false
			return nil, errors.Join(err, resetErr, closeErr)
		}
		result, execErr := conn.ExecContext(ctx, query)
		resetErr := resetSchemaLockTimeout(conn)
		closeErr := conn.Close()
		if closeErr != nil {
			closeErr = fmt.Errorf("close schema connection: %w", closeErr)
		}
		closeConn = false
		return result, errors.Join(execErr, resetErr, closeErr)
	})
}

func resetSchemaLockTimeout(conn *sql.Conn) error {
	resetCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(resetCtx, "SELECT set_config('lock_timeout', '0', false)"); err != nil {
		return fmt.Errorf("reset schema lock timeout: %w", err)
	}
	return nil
}

// dropInvalidConcurrentIndexes removes invalid indexes left by failed
// concurrent index builds so IF NOT EXISTS cannot silently skip a broken index.
func (database SQLDB) dropInvalidConcurrentIndexes(ctx context.Context, conn *sql.Conn, indexNames []string) error {
	for _, indexName := range indexNames {
		rows, err := conn.QueryContext(ctx, `
SELECT n.nspname, c.relname
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = $1
  AND n.nspname = current_schema()
  AND i.indisvalid = FALSE
`, indexName)
		if err != nil {
			return fmt.Errorf("query invalid concurrent index %s: %w", indexName, err)
		}

		type invalidIndex struct {
			schema string
			name   string
		}
		var invalidIndexes []invalidIndex
		for rows.Next() {
			var idx invalidIndex
			if err := rows.Scan(&idx.schema, &idx.name); err != nil {
				closeErr := rows.Close()
				return errors.Join(fmt.Errorf("scan invalid concurrent index %s: %w", indexName, err), closeErr)
			}
			invalidIndexes = append(invalidIndexes, idx)
		}
		if err := rows.Err(); err != nil {
			closeErr := rows.Close()
			return errors.Join(fmt.Errorf("iterate invalid concurrent index %s: %w", indexName, err), closeErr)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close invalid concurrent index rows %s: %w", indexName, err)
		}

		for _, idx := range invalidIndexes {
			qualifiedName := quoteSQLIdentifier(idx.schema) + "." + quoteSQLIdentifier(idx.name)
			if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+qualifiedName); err != nil {
				return fmt.Errorf("drop invalid concurrent index %s: %w", qualifiedName, err)
			}
		}
	}
	return nil
}

// concurrentIndexNamesForInvalidCleanup extracts the index names from
// CREATE INDEX CONCURRENTLY statements whose retry path needs invalid cleanup.
func concurrentIndexNamesForInvalidCleanup(query string) []string {
	matches := concurrentIndexNamePattern.FindAllStringSubmatch(query, -1)
	names := make([]string, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		name := unquoteSQLIdentifier(match[1])
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}

// unquoteSQLIdentifier decodes the quoted identifier form used in schema SQL.
func unquoteSQLIdentifier(identifier string) string {
	if len(identifier) >= 2 && identifier[0] == '"' && identifier[len(identifier)-1] == '"' {
		return strings.ReplaceAll(identifier[1:len(identifier)-1], `""`, `"`)
	}
	return identifier
}

// quoteSQLIdentifier quotes catalog-derived identifiers before DDL execution.
func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// Begin opens a transaction against the wrapped database.
func (database SQLDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}

	return SQLTx{Tx: tx}, nil
}

// BeginReadOnlyRepeatableRead opens a read-only repeatable-read transaction.
func (database SQLDB) BeginReadOnlyRepeatableRead(ctx context.Context) (db.Transaction, error) {
	tx, err := database.DB.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return nil, err
	}

	return SQLTx{Tx: tx}, nil
}

// OpenBackfillPageConn opens a dedicated connection for one bounded backfill
// page (issue #11460). The backfill page runner opens one connection per page,
// runs the page in its own short transaction on it, and closes it when the
// page finishes. A dedicated connection is what lets the runner stamp SET
// LOCAL statement_timeout and application_name per page without touching the
// pooled session state and without opening extra counted transactions on the
// store handle.
func (database SQLDB) OpenBackfillPageConn(ctx context.Context) (backfill.PageConn, error) {
	conn, err := database.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	return &backfillPageConn{conn: conn}, nil
}

// backfillPageConn is one dedicated connection for a bounded backfill load.
// Its transactions are plain read-committed page transactions: each one lives
// only for its page, so no snapshot is ever held across client-side
// processing.
type backfillPageConn struct {
	conn *sql.Conn
}

// QueryContext implements Queryer against the dedicated connection.
func (c *backfillPageConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

// ExecContext implements Executor against the dedicated connection.
func (c *backfillPageConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

// Begin opens a page transaction on the dedicated connection.
func (c *backfillPageConn) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := c.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return SQLTx{Tx: tx}, nil
}

// Close returns the dedicated connection to the pool.
func (c *backfillPageConn) Close() error {
	return c.conn.Close()
}

// SQLTx adapts a *sql.Tx into the storage transaction surface.
type SQLTx struct {
	Tx *sql.Tx
}

// QueryContext implements Queryer against a sql.Tx.
func (tx SQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.Tx.QueryContext(ctx, query, args...)
}

// ExecContext implements Executor against a sql.Tx.
func (tx SQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.Tx.ExecContext(ctx, query, args...)
}

// Commit commits the wrapped transaction.
func (tx SQLTx) Commit() error {
	return tx.Tx.Commit()
}

// Rollback rolls back the wrapped transaction.
func (tx SQLTx) Rollback() error {
	return tx.Tx.Rollback()
}

// sqlReadStore keeps the concrete SQL handle private to the compatibility
// adapter. Callers receive only the read methods in db.ReadStore.
type sqlReadStore struct {
	handle *sql.DB
}

var _ db.ReadStore = sqlReadStore{}

// NewSQLReadStore adapts an existing SQL pool to the narrow read contract.
// It provides compatibility for deployments using one pool for both roles.
// See read-access.md for the connection contract.
func NewSQLReadStore(handle *sql.DB) db.ReadStore {
	if handle == nil {
		return nil
	}
	return sqlReadStore{handle: handle}
}

func (store sqlReadStore) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return store.handle.QueryContext(ctx, query, args...)
}

func (store sqlReadStore) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return store.handle.QueryRowContext(ctx, query, args...)
}

func (store sqlReadStore) BeginReadOnlySnapshot(ctx context.Context) (db.ReadTransaction, error) {
	tx, err := store.handle.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return sqlReadTransaction{handle: tx}, nil
}

type sqlReadTransaction struct {
	handle *sql.Tx
}

var _ db.ReadTransaction = sqlReadTransaction{}

func (tx sqlReadTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.handle.QueryContext(ctx, query, args...)
}

func (tx sqlReadTransaction) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return tx.handle.QueryRowContext(ctx, query, args...)
}

func (tx sqlReadTransaction) Commit() error {
	return tx.handle.Commit()
}

func (tx sqlReadTransaction) Rollback() error {
	return tx.handle.Rollback()
}
