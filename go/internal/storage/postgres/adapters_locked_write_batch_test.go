// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5"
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
	tags     []pgconn.CommandTag
	execErrs []error
	next     int
	lockWait float64
	scanErr  error
}

func (f *fakeBatchResults) Exec() (pgconn.CommandTag, error) {
	idx := f.next
	f.next++
	if idx < len(f.execErrs) && f.execErrs[idx] != nil {
		return pgconn.CommandTag{}, f.execErrs[idx]
	}
	return f.tags[idx], nil
}

func (f *fakeBatchResults) Query() (pgx.Rows, error) { return nil, errors.New("unused") }

func (f *fakeBatchResults) QueryRow() pgx.Row {
	wait := f.lockWait
	if wait == 0 && f.scanErr == nil {
		wait = 0.01
	}
	return fakeBatchRow{wait: wait, err: f.scanErr}
}

func (f *fakeBatchResults) Close() error { return nil }

func (*fakeBatchResults) Tx() pgx.Tx { return nil }

// fakeBatchRow answers the lock statement's single float column.
type fakeBatchRow struct {
	wait float64
	err  error
}

func (r fakeBatchRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*float64) = r.wait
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

// failingConnConnector is a minimal driver.Connector whose Connect always fails
// with err, exercising SQLDB.ExecLockedWriteBatch's connection-acquire failure.
type failingConnConnector struct{ err error }

func (c failingConnConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.err }

func (c failingConnConnector) Driver() driver.Driver { return failingConnDriver(c) }

type failingConnDriver struct{ err error }

func (d failingConnDriver) Open(string) (driver.Conn, error) { return nil, d.err }

func TestReadLockedWriteBatchSuccess(t *testing.T) {
	t.Parallel()

	results := &fakeBatchResults{
		tags: []pgconn.CommandTag{
			pgconn.NewCommandTag("BEGIN"),
			pgconn.NewCommandTag("UPDATE 3"),
			pgconn.NewCommandTag("COMMIT"),
		},
		lockWait: 0.25,
	}
	var got db.LockedWriteResult
	if err := readLockedWriteBatch(results, &got); err != nil {
		t.Fatalf("readLockedWriteBatch() error = %v, want nil", err)
	}
	want := db.LockedWriteResult{
		LockGranted:     true,
		LockWaitSeconds: 0.25,
		RowsAffected:    3,
	}
	if got != want {
		t.Fatalf("readLockedWriteBatch() result = %+v, want %+v", got, want)
	}
}

func TestReadLockedWriteBatchWrapsStatementErrors(t *testing.T) {
	t.Parallel()

	cause := errors.New("statement sentinel")
	for _, tc := range []struct {
		name            string
		results         *fakeBatchResults
		wantLockGranted bool
		wantLockWait    float64
		wantRows        int64
	}{
		{
			name: "begin",
			results: &fakeBatchResults{
				tags:     []pgconn.CommandTag{pgconn.NewCommandTag("BEGIN")},
				execErrs: []error{cause},
			},
		},
		{
			name: "lock",
			results: &fakeBatchResults{
				tags:    []pgconn.CommandTag{pgconn.NewCommandTag("BEGIN")},
				scanErr: cause,
			},
		},
		{
			name: "write",
			results: &fakeBatchResults{
				tags:     []pgconn.CommandTag{pgconn.NewCommandTag("BEGIN"), pgconn.NewCommandTag("UPDATE 0")},
				execErrs: []error{nil, cause},
				lockWait: 0.25,
			},
			wantLockGranted: true,
			wantLockWait:    0.25,
		},
		{
			name: "commit",
			results: &fakeBatchResults{
				tags:     []pgconn.CommandTag{pgconn.NewCommandTag("BEGIN"), pgconn.NewCommandTag("UPDATE 4"), pgconn.NewCommandTag("COMMIT")},
				execErrs: []error{nil, nil, cause},
				lockWait: 0.25,
			},
			wantLockGranted: true,
			wantLockWait:    0.25,
			wantRows:        4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got db.LockedWriteResult
			err := readLockedWriteBatch(tc.results, &got)
			if !errors.Is(err, cause) {
				t.Fatalf("readLockedWriteBatch() error = %v, want wrapped %v", err, cause)
			}
			if got.LockGranted != tc.wantLockGranted {
				t.Fatalf("LockGranted = %t, want %t", got.LockGranted, tc.wantLockGranted)
			}
			if got.LockWaitSeconds != tc.wantLockWait {
				t.Fatalf("LockWaitSeconds = %v, want %v", got.LockWaitSeconds, tc.wantLockWait)
			}
			if got.RowsAffected != tc.wantRows {
				t.Fatalf("RowsAffected = %d, want %d", got.RowsAffected, tc.wantRows)
			}
		})
	}
}

func TestSQLDBExecLockedWriteBatchConnErrorWrapsCause(t *testing.T) {
	t.Parallel()

	cause := errors.New("dial sentinel")
	pool := sql.OpenDB(failingConnConnector{err: cause})
	t.Cleanup(func() { _ = pool.Close() })

	_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
	if !errors.Is(err, cause) {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want wrapped %v", err, cause)
	}
}

func TestSQLDBExecLockedWriteBatchRejectsNonStdlibDriver(t *testing.T) {
	t.Parallel()

	connector := &queryRecordingConnector{}
	pool := sql.OpenDB(connector)
	t.Cleanup(func() { _ = pool.Close() })

	_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
	if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if len(connector.queries) != 0 {
		t.Fatalf("non-stdlib driver ran queries %q, want none", connector.queries)
	}
}

// queryRecordingConnector is a minimal non-stdlib driver.Connector that
// records every query it is asked to run, so tests can prove a rejected
// code path executed none.
type queryRecordingConnector struct{ queries []string }

func (c *queryRecordingConnector) Connect(context.Context) (driver.Conn, error) {
	return &queryRecordingConn{owner: c}, nil
}

func (c *queryRecordingConnector) Driver() driver.Driver {
	return queryRecordingDriver{owner: c}
}

type queryRecordingDriver struct{ owner *queryRecordingConnector }

func (d queryRecordingDriver) Open(string) (driver.Conn, error) {
	return &queryRecordingConn{owner: d.owner}, nil
}

type queryRecordingConn struct{ owner *queryRecordingConnector }

func (c *queryRecordingConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("queryRecordingConn: Prepare unused")
}

func (c *queryRecordingConn) Close() error { return nil }

func (c *queryRecordingConn) Begin() (driver.Tx, error) {
	return nil, errors.New("queryRecordingConn: Begin unused")
}

func (c *queryRecordingConn) Ping(context.Context) error { return nil }

func (c *queryRecordingConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.owner.queries = append(c.owner.queries, query)
	return nil, errors.New("queryRecordingConn: unexpected query")
}
