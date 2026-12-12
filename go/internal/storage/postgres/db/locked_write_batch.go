// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package db

import (
	"context"
	"errors"
)

// ErrLockedWriteBatchUnsupported reports a handle or driver that cannot send a
// LockedWriteBatch in one flush. That includes a pgx connection whose
// default_query_exec_mode is simple_protocol, which would join the batch into
// one simple Query instead of sending it over the extended protocol. A caller
// that needs the batch must not fall back to separate statements: the
// guarantee the batch gives is lost there.
var ErrLockedWriteBatchUnsupported = errors.New("handle cannot send a locked write batch")

// LockedWriteBatch is one explicit READ COMMITTED transaction that a
// LockedWriteBatcher sends to PostgreSQL in a single client flush:
//
//	BEGIN ISOLATION LEVEL READ COMMITTED; LockSQL; WriteSQL; COMMIT
//
// Each statement takes its own snapshot, so WriteSQL reads every row committed
// before LockSQL's lock was granted. No client round trip falls between the
// lock grant and COMMIT: the server holds the lock only while it runs WriteSQL
// and the commit.
//
// If the server receives only part of the flush (the client host or its
// network dies mid-write), it runs the statements it has, lock included, and
// waits for the rest until it sees the socket fail.
// idle_in_transaction_session_timeout does not bound that wait: PostgreSQL
// arms it only when it sends ReadyForQuery, which follows Sync. Such a
// session shows state active, wait_event ClientRead. The pool's dead-client
// bound (storage/postgres/deadclient) is what ends it. A flush that fits one
// TCP segment cannot arrive in part; the partition lease batches are pinned
// to that size in pgx's default cache_statement exec mode, for typical
// domain and owner string lengths (long keys or TLS record framing can
// still split the write).
type LockedWriteBatch struct {
	// Summary is a bounded constant naming the batch. InstrumentedDB stamps
	// it on the postgres.exec span as db.query.summary.
	Summary string
	// LockSQL takes the lock and returns exactly one row with one float8
	// column: the seconds from transaction start until the lock was granted,
	// measured on the server. The client cannot time the wait itself, because
	// the server returns the batch's results only after COMMIT.
	LockSQL  string
	LockArgs []any
	// WriteSQL is the statement the lock guards.
	WriteSQL  string
	WriteArgs []any
}

// LockedWriteResult reports what a LockedWriteBatch did.
type LockedWriteResult struct {
	// LockGranted is true once LockSQL returned its row.
	LockGranted bool
	// LockWaitSeconds is LockSQL's server-measured wait; meaningful only when
	// LockGranted is true.
	LockWaitSeconds float64
	// RowsAffected is WriteSQL's affected-row count.
	RowsAffected int64
}

// LockedWriteBatcher sends a LockedWriteBatch on ctx and reads its results.
//
// It returns nil only when COMMIT completed. On any error the connection goes
// back to its pool idle (rolled back) or is discarded, so no aborted or open
// transaction outlives the call. An error does not prove the transaction
// rolled back: a COMMIT whose result was lost may have committed. A batch
// needs an extended-protocol exec mode: under
// default_query_exec_mode=simple_protocol it fails with
// ErrLockedWriteBatchUnsupported before any statement runs, and the
// connection stays pooled.
type LockedWriteBatcher interface {
	ExecLockedWriteBatch(context.Context, LockedWriteBatch) (LockedWriteResult, error)
}
