// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Statements that open and close a locked write batch. BEGIN pins READ
// COMMITTED so every statement in the batch takes its own snapshot even when
// the session default is stricter.
const (
	beginLockedWriteBatchSQL  = "BEGIN ISOLATION LEVEL READ COMMITTED"
	commitLockedWriteBatchSQL = "COMMIT"
)

// errLockedWriteBatchNotCommitted reports a COMMIT that answered with a tag
// other than COMMIT, which PostgreSQL sends when the transaction had already
// aborted.
var errLockedWriteBatchNotCommitted = errors.New("locked write batch did not commit")

// ExecLockedWriteBatch implements db.LockedWriteBatcher over one pooled pgx
// connection: BEGIN, the lock, the write, and COMMIT are queued in one pgx
// batch and go to the server in one flush. A connection that has not prepared
// the statements yet prepares them first in a round trip of its own, before
// BEGIN, so no lock is held then.
//
// The batch is sent and read on ctx, never on a detached context. When ctx
// ends mid-batch, pgx closes the connection and sends the server a cancel
// request; the pool discards the closed connection. On any other error the
// transaction is rolled back on ctx, and the connection is discarded if that
// rollback cannot run. The returned error wraps the batch's own cause.
func (database SQLDB) ExecLockedWriteBatch(ctx context.Context, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	if database.DB == nil {
		return db.LockedWriteResult{}, fmt.Errorf("postgres SQLDB requires a database handle")
	}
	conn, err := database.DB.Conn(ctx)
	if err != nil {
		return db.LockedWriteResult{}, fmt.Errorf("acquire locked write batch connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var (
		result   db.LockedWriteResult
		batchErr error
	)
	rawErr := conn.Raw(func(driverConn any) error {
		stdlibConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			batchErr = fmt.Errorf("driver %T: %w", driverConn, db.ErrLockedWriteBatchUnsupported)
			return nil
		}
		pgxConn := stdlibConn.Conn()
		if mode := pgxConn.Config().DefaultQueryExecMode; !lockedWriteBatchExecModeSupported(mode) {
			batchErr = fmt.Errorf("locked write batch requires an extended-protocol exec mode, got %v: %w", mode, db.ErrLockedWriteBatchUnsupported)
			return nil
		}
		result, batchErr = sendLockedWriteBatch(ctx, pgxConn, batch)
		if batchErr == nil {
			return nil
		}
		// driver.ErrBadConn makes database/sql discard the connection
		// instead of pooling it.
		return settleFailedLockedWriteBatch(ctx, pgxConn)
	})
	if batchErr != nil {
		return result, batchErr
	}
	// conn.Raw fails without running the callback only on a Conn that is
	// already closed, which cannot happen here. Keep the branch: without it a
	// new database/sql failure mode would return a zero result and no error.
	if rawErr != nil {
		return result, fmt.Errorf("locked write batch connection: %w", rawErr)
	}
	return result, nil
}

// lockedWriteBatchExecModeSupported reports whether a pgx exec mode sends
// the batch over the extended protocol. Simple protocol joins the statements
// into one simple Query, a different wire shape that no lease proof ran, so
// the batch fails closed under it instead of sending that shape silently.
// The zero value and any future mode fail closed too: only the four
// extended-protocol modes below are allowed.
func lockedWriteBatchExecModeSupported(mode pgx.QueryExecMode) bool {
	switch mode {
	case pgx.QueryExecModeCacheStatement, pgx.QueryExecModeCacheDescribe,
		pgx.QueryExecModeDescribeExec, pgx.QueryExecModeExec:
		return true
	default:
		return false
	}
}

// newLockedWriteBatch queues BEGIN, the lock, the write, and COMMIT, in that
// order, as one pgx batch.
func newLockedWriteBatch(batch db.LockedWriteBatch) *pgx.Batch {
	queued := &pgx.Batch{}
	queued.Queue(beginLockedWriteBatchSQL)
	queued.Queue(batch.LockSQL, batch.LockArgs...)
	queued.Queue(batch.WriteSQL, batch.WriteArgs...)
	queued.Queue(commitLockedWriteBatchSQL)
	return queued
}

// sendLockedWriteBatch sends the batch and reads every result. The server
// returns results only after its single Sync, so the reads below do not
// trigger further round trips.
func sendLockedWriteBatch(ctx context.Context, conn *pgx.Conn, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	var result db.LockedWriteResult
	results := conn.SendBatch(ctx, newLockedWriteBatch(batch))
	err := readLockedWriteBatch(results, &result)
	if closeErr := results.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("close locked write batch: %w", closeErr)
	}
	return result, err
}

func readLockedWriteBatch(results pgx.BatchResults, result *db.LockedWriteResult) error {
	if _, err := results.Exec(); err != nil {
		return fmt.Errorf("locked write batch begin: %w", err)
	}
	if err := results.QueryRow().Scan(&result.LockWaitSeconds); err != nil {
		return fmt.Errorf("locked write batch lock: %w", err)
	}
	result.LockGranted = true
	tag, err := results.Exec()
	if err != nil {
		return fmt.Errorf("locked write batch write: %w", err)
	}
	result.RowsAffected = tag.RowsAffected()
	tag, err = results.Exec()
	if err != nil {
		return fmt.Errorf("locked write batch commit: %w", err)
	}
	if tag.String() != commitLockedWriteBatchSQL {
		return fmt.Errorf("locked write batch commit answered %q: %w", tag.String(), errLockedWriteBatchNotCommitted)
	}
	return nil
}

// settleFailedLockedWriteBatch leaves a connection whose batch failed either
// idle outside any transaction (returns nil, the pool keeps it) or marked for
// discard (returns driver.ErrBadConn). A transaction a failed statement
// aborted holds no locks, but the connection must not return to the pool
// inside it.
func settleFailedLockedWriteBatch(ctx context.Context, conn *pgx.Conn) error {
	pgConn := conn.PgConn()
	if pgConn.IsClosed() {
		return driver.ErrBadConn
	}
	if pgConn.TxStatus() == 'I' {
		return nil
	}
	if _, err := conn.Exec(ctx, "ROLLBACK"); err != nil || pgConn.TxStatus() != 'I' {
		return driver.ErrBadConn
	}
	return nil
}
