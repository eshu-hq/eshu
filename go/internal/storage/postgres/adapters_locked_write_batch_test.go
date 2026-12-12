// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestNewLockedWriteBatchQueuesBeginLockWriteCommit pins the statements a
// locked write batch sends and their order (#12568). BEGIN must pin READ
// COMMITTED: under a stricter session default, the write would read the
// snapshot of the transaction's first statement, taken before the lock wait.
// The lock must run before the write, and COMMIT last. Every statement is
// queued in one pgx batch, which goes to the server in one flush.
func TestNewLockedWriteBatchQueuesBeginLockWriteCommit(t *testing.T) {
	t.Parallel()

	batch := newLockedWriteBatch(db.LockedWriteBatch{
		LockSQL:   "SELECT lock($1)",
		LockArgs:  []any{"domain"},
		WriteSQL:  "UPDATE t SET v = $1",
		WriteArgs: []any{7},
	})
	var statements []string
	for _, queued := range batch.QueuedQueries {
		statements = append(statements, queued.SQL)
	}
	want := []string{"BEGIN ISOLATION LEVEL READ COMMITTED", "SELECT lock($1)", "UPDATE t SET v = $1", "COMMIT"}
	if !slices.Equal(statements, want) {
		t.Fatalf("locked write batch statements = %q, want %q", statements, want)
	}
	if args := batch.QueuedQueries[1].Arguments; !slices.Equal(args, []any{"domain"}) {
		t.Fatalf("lock arguments = %v, want [domain]", args)
	}
	if args := batch.QueuedQueries[2].Arguments; !slices.Equal(args, []any{7}) {
		t.Fatalf("write arguments = %v, want [7]", args)
	}
	if len(batch.QueuedQueries[0].Arguments) != 0 || len(batch.QueuedQueries[3].Arguments) != 0 {
		t.Fatal("BEGIN and COMMIT must carry no arguments")
	}
}

// TestLockedWriteBatchExecModeSupported pins the fail-closed exec-mode rule
// (#12568): only the four extended-protocol modes may send the batch.
// simple_protocol may not, because pgx would join the statements into one
// simple Query, a wire shape the lease proofs never ran. The zero value and
// any out-of-range or future mode are refused too: the guard is an
// allowlist, not a denylist of simple_protocol alone.
func TestLockedWriteBatchExecModeSupported(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		mode pgx.QueryExecMode
		want bool
	}{
		{name: "cache_statement", mode: pgx.QueryExecModeCacheStatement, want: true},
		{name: "cache_describe", mode: pgx.QueryExecModeCacheDescribe, want: true},
		{name: "describe_exec", mode: pgx.QueryExecModeDescribeExec, want: true},
		{name: "exec", mode: pgx.QueryExecModeExec, want: true},
		{name: "simple_protocol", mode: pgx.QueryExecModeSimpleProtocol, want: false},
		{name: "zero", mode: pgx.QueryExecMode(0), want: false},
		{name: "out_of_range", mode: pgx.QueryExecMode(99), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := lockedWriteBatchExecModeSupported(tc.mode); got != tc.want {
				t.Errorf("lockedWriteBatchExecModeSupported(%v) = %t, want %t", tc.mode, got, tc.want)
			}
		})
	}
}

// fakeBatchResults serves a fixed tag sequence to readLockedWriteBatch.
type fakeBatchResults struct {
	tags []pgconn.CommandTag
	next int
}

func (f *fakeBatchResults) Exec() (pgconn.CommandTag, error) {
	tag := f.tags[f.next]
	f.next++
	return tag, nil
}

func (f *fakeBatchResults) Query() (pgx.Rows, error) { return nil, errors.New("unused") }

func (f *fakeBatchResults) QueryRow() pgx.Row { return fakeBatchRow{} }

func (f *fakeBatchResults) Close() error { return nil }

// fakeBatchRow answers the lock statement's single float column.
type fakeBatchRow struct{}

func (fakeBatchRow) Scan(dest ...any) error {
	*dest[0].(*float64) = 0.01
	return nil
}

// TestReadLockedWriteBatchRejectsNonCommitTag pins that a COMMIT answered
// with any other tag (PostgreSQL sends ROLLBACK when the transaction had
// already aborted) is an error, never a silent success (#12568).
func TestReadLockedWriteBatchRejectsNonCommitTag(t *testing.T) {
	t.Parallel()

	results := &fakeBatchResults{tags: []pgconn.CommandTag{
		pgconn.NewCommandTag("BEGIN"),
		pgconn.NewCommandTag("UPDATE 1"),
		pgconn.NewCommandTag("ROLLBACK"),
	}}
	var result db.LockedWriteResult
	err := readLockedWriteBatch(results, &result)
	if !errors.Is(err, errLockedWriteBatchNotCommitted) {
		t.Fatalf("readLockedWriteBatch() error = %v, want errLockedWriteBatchNotCommitted", err)
	}
}

// TestSQLDBExecLockedWriteBatchRequiresHandle keeps a zero SQLDB from
// panicking on a nil pool.
func TestSQLDBExecLockedWriteBatchRequiresHandle(t *testing.T) {
	t.Parallel()

	if _, err := (SQLDB{}).ExecLockedWriteBatch(context.Background(), db.LockedWriteBatch{}); err == nil {
		t.Fatal("ExecLockedWriteBatch() over a nil pool error = nil, want error")
	}
}

// TestInstrumentedDBExecLockedWriteBatchRequiresInnerCapability pins that the
// wrapper forwards the capability and never degrades it: an inner handle that
// cannot send the batch yields db.ErrLockedWriteBatchUnsupported.
func TestInstrumentedDBExecLockedWriteBatchRequiresInnerCapability(t *testing.T) {
	t.Parallel()

	inner := &instrumentedTestExecQueryer{}
	_, err := (&InstrumentedDB{Inner: inner, StoreName: "reducer"}).ExecLockedWriteBatch(
		context.Background(), db.LockedWriteBatch{Summary: "s"})
	if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if inner.execCalled || inner.queryCalled {
		t.Fatal("ExecLockedWriteBatch() ran a statement on an unsupported inner handle")
	}
}
