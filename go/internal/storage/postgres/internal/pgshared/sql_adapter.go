// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// SQLDB adapts a *sql.DB into the queue storage interface surface
// (db.ExecQueryer plus transaction begin). It mirrors the core methods of
// the root postgres.SQLDB adapter byte-for-byte — plain passthrough
// Query/Exec and the same Begin/BeginReadOnlyRepeatableRead transaction
// options — so the queue packages and their tests drive a real database
// handle without importing the root package, whose SQLDB also carries the
// schema-bootstrap, locked-write-batch, and search-COPY methods that stay
// root-side (Wave 1A-L3, #13538). Production wiring keeps constructing the
// root adapter; both satisfy the same db interfaces the queues consume.
type SQLDB struct {
	DB *sql.DB
}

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

// Begin opens a transaction against the sql.DB.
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
