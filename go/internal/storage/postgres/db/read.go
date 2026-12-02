// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package db

import (
	"context"
	"errors"
)

// ErrSnapshotReservationCapacity means a snapshot set could not reserve its
// guarded reader permits before its internal wait expired. No transaction or
// business query started, and all partial reservations were released.
var ErrSnapshotReservationCapacity = errors.New("snapshot reader reservation capacity unavailable")

// ErrSnapshotExportUnqualified means a snapshot set was refused because the
// PostgreSQL reader build is not qualified for pg_export_snapshot and SET
// TRANSACTION SNAPSHOT (#7957). The refusal happens before any transaction
// begins or any snapshot is exported, so no business SQL runs: the pre-borrow
// check borrows nothing, and the per-connection recheck releases the
// connections it fenced before their BEGIN. It is a
// permanent configuration state until the operator upgrades the reader build or
// declares a qualified one: callers must not retry it, must not fall back to a
// single statement or to independent snapshots, and must answer it as a
// non-retryable unavailability.
var ErrSnapshotExportUnqualified = errors.New("shared snapshot export refused: PostgreSQL reader build is not qualified")

// Row scans one result without exposing the underlying SQL connection.
type Row interface {
	Scan(...any) error
}

// RowQueryer reads one row on the same guarded connection as Queryer.
type RowQueryer interface {
	QueryRowContext(context.Context, string, ...any) Row
}

// ReadTransaction shares one read-only repeatable-read snapshot until Commit,
// Rollback, or cancellation. Its snapshot cursor rejects *sql.RawBytes
// destinations before scanning; use *[]byte for copied byte values. It has
// no write or raw transaction surface.
type ReadTransaction interface {
	Queryer
	RowQueryer
	Commit() error
	Rollback() error
}

// ReadSnapshotBeginner opens a guarded read-only repeatable-read transaction.
type ReadSnapshotBeginner interface {
	BeginReadOnlySnapshot(context.Context) (ReadTransaction, error)
}

// ReadSnapshotSet holds multiple query-only readers on one exported snapshot.
// Reader indexes are stable for the lifetime of the set; Close releases every
// transaction and connection owned by it.
type ReadSnapshotSet interface {
	Reader(index int) (Queryer, error)
	Close() error
}

// ReadSnapshotSetBeginner opens a group whose members share one read-only
// repeatable-read snapshot. Count includes the exporting reader.
type ReadSnapshotSetBeginner interface {
	MaxReadConnections() int
	BeginReadOnlySnapshotSet(context.Context, int) (ReadSnapshotSet, error)
}

// ReadStore combines guarded cursor, row, and snapshot reads.
type ReadStore interface {
	Queryer
	RowQueryer
	ReadSnapshotBeginner
}

// LSNFencedReader executes a read-only repeatable-read callback on a streaming
// standby whose replayed WAL is at or past minLSN, transparently falling back
// to the primary when LSN-fenced routing is disabled, standby replay lags past
// the bounded wait budget, or a standby error (including SQLSTATE 40001 hot
// standby recovery conflicts) occurs. Callbacks must be idempotent because a
// standby failure retries the callback once on the primary.
type LSNFencedReader interface {
	ReadAtOrAfterLSN(ctx context.Context, minLSN string, fn func(context.Context, Queryer) error) error
}
