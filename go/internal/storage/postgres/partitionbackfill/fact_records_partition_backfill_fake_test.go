// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file holds the offline fakes behind the partition-backfill unit
// tests: an in-memory db.Queryer/ExecQueryer/Beginner/Transaction driven by
// an explicit FIFO script, so every nil guard, error wrap, phase dispatch,
// and cursor branch is provable without ESHU_POSTGRES_DSN.

// errFakeBackfillIO is the sentinel every scripted fake failure wraps. Tests
// assert it with errors.Is, which also kills the %w->%v errwrap mutants:
// dropping the chain breaks errors.Is.
var errFakeBackfillIO = errors.New("fake partition backfill I/O failure")

// fakeBackfillRows is a scripted db.Rows: data holds one []any per row,
// queryErr surfaces from Err, scanErr surfaces from Scan.
type fakeBackfillRows struct {
	data     [][]any
	idx      int
	queryErr error
	scanErr  error
	closed   bool
}

// fakeBackfillRow builds a single-row result.
func fakeBackfillRow(vals ...any) *fakeBackfillRows {
	return &fakeBackfillRows{data: [][]any{vals}}
}

func (r *fakeBackfillRows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}

func (r *fakeBackfillRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.idx < 1 || r.idx > len(r.data) {
		return errors.New("fake partition backfill rows have no current row")
	}
	cols := r.data[r.idx-1]
	if len(dest) != len(cols) {
		return fmt.Errorf("fake partition backfill scan wants %d destinations for %d columns", len(dest), len(cols))
	}
	for i := range dest {
		if err := assignFakeBackfillValue(dest[i], cols[i]); err != nil {
			return err
		}
	}
	return nil
}

func assignFakeBackfillValue(dest, val any) error {
	switch p := dest.(type) {
	case *string:
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("fake partition backfill scan cannot assign %T to *string", val)
		}
		*p = s
		return nil
	case *bool:
		b, ok := val.(bool)
		if !ok {
			return fmt.Errorf("fake partition backfill scan cannot assign %T to *bool", val)
		}
		*p = b
		return nil
	case *int64:
		switch n := val.(type) {
		case int64:
			*p = n
			return nil
		case int:
			*p = int64(n)
			return nil
		default:
			return fmt.Errorf("fake partition backfill scan cannot assign %T to *int64", val)
		}
	case *int:
		switch n := val.(type) {
		case int:
			*p = n
			return nil
		case int64:
			*p = int(n)
			return nil
		default:
			return fmt.Errorf("fake partition backfill scan cannot assign %T to *int", val)
		}
	default:
		return fmt.Errorf("fake partition backfill scan rejects destination %T", dest)
	}
}

func (r *fakeBackfillRows) Err() error { return r.queryErr }

func (r *fakeBackfillRows) Close() error {
	r.closed = true
	return nil
}

// fakeBackfillResult is a scripted sql.Result with an optional
// RowsAffected failure.
type fakeBackfillResult struct {
	affected int64
	rowsErr  error
}

func (r fakeBackfillResult) LastInsertId() (int64, error) {
	return 0, errors.New("fake partition backfill result has no insert id")
}

func (r fakeBackfillResult) RowsAffected() (int64, error) {
	return r.affected, r.rowsErr
}

// fakeBackfillStep is one scripted driver interaction. Query and exec steps
// assert the statement contains a fragment, so a reordered implementation
// fails the test instead of silently consuming the wrong fixture.
type fakeBackfillStep struct {
	op       string // "query", "exec", "begin", "commit"
	contains string
	rows     *fakeBackfillRows
	queryErr error
	affected int64
	rowsErr  error
	execErr  error
	err      error
}

func backfillQueryStep(contains string, rows *fakeBackfillRows) fakeBackfillStep {
	return fakeBackfillStep{op: "query", contains: contains, rows: rows}
}

func backfillQueryErrStep(contains string, err error) fakeBackfillStep {
	return fakeBackfillStep{op: "query", contains: contains, queryErr: err}
}

func backfillExecStep(contains string, affected int64) fakeBackfillStep {
	return fakeBackfillStep{op: "exec", contains: contains, affected: affected}
}

func backfillExecErrStep(contains string, err error) fakeBackfillStep {
	return fakeBackfillStep{op: "exec", contains: contains, execErr: err}
}

func backfillRowsAffectedErrStep(contains string, err error) fakeBackfillStep {
	return fakeBackfillStep{op: "exec", contains: contains, affected: 1, rowsErr: err}
}

func backfillBeginErrStep(err error) fakeBackfillStep {
	return fakeBackfillStep{op: "begin", err: err}
}

func backfillCommitErrStep(err error) fakeBackfillStep {
	return fakeBackfillStep{op: "commit", err: err}
}

// fakeBackfillDB scripts Beginner, ExecQueryer, and Transaction on one FIFO.
// Begin returns itself; Commit consumes a scripted commit step only when the
// test queued one (a failing commit), and Rollback only counts.
type fakeBackfillDB struct {
	steps     []fakeBackfillStep
	queries   []string
	execs     []string
	begins    int
	commits   int
	rollbacks int
}

var (
	_ db.Beginner    = (*fakeBackfillDB)(nil)
	_ db.ExecQueryer = (*fakeBackfillDB)(nil)
	_ db.Transaction = (*fakeBackfillDB)(nil)
)

func (f *fakeBackfillDB) pop(op string) fakeBackfillStep {
	if len(f.steps) == 0 {
		return fakeBackfillStep{op: op, err: fmt.Errorf("fake partition backfill db has no scripted %s step", op)}
	}
	step := f.steps[0]
	f.steps = f.steps[1:]
	return step
}

func (f *fakeBackfillDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	step := f.pop("query")
	if step.op != "query" {
		return nil, fmt.Errorf("fake partition backfill db expected a query, scripted %q", step.op)
	}
	if step.contains != "" && !strings.Contains(query, step.contains) {
		return nil, fmt.Errorf("fake partition backfill query %q lacks %q", query, step.contains)
	}
	if step.queryErr != nil {
		return nil, step.queryErr
	}
	if step.rows == nil {
		return nil, fmt.Errorf("fake partition backfill query %q has no scripted rows", step.contains)
	}
	return step.rows, nil
}

func (f *fakeBackfillDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	step := f.pop("exec")
	if step.op != "exec" {
		return nil, fmt.Errorf("fake partition backfill db expected an exec, scripted %q", step.op)
	}
	if step.contains != "" && !strings.Contains(query, step.contains) {
		return nil, fmt.Errorf("fake partition backfill exec %q lacks %q", query, step.contains)
	}
	if step.execErr != nil {
		return nil, step.execErr
	}
	if step.err != nil {
		return nil, step.err
	}
	return fakeBackfillResult{affected: step.affected, rowsErr: step.rowsErr}, nil
}

func (f *fakeBackfillDB) Begin(_ context.Context) (db.Transaction, error) {
	f.begins++
	if len(f.steps) > 0 && f.steps[0].op == "begin" {
		step := f.pop("begin")
		if step.err != nil {
			return nil, step.err
		}
	}
	return f, nil
}

func (f *fakeBackfillDB) Commit() error {
	f.commits++
	if len(f.steps) > 0 && f.steps[0].op == "commit" {
		step := f.pop("commit")
		return step.err
	}
	return nil
}

func (f *fakeBackfillDB) Rollback() error {
	f.rollbacks++
	return nil
}

// backfillLockRows scripts one progress-row lock result.
func backfillLockRows(phase, cursor string, copied, deltas int64, built int) *fakeBackfillRows {
	return fakeBackfillRow(phase, cursor, copied, deltas, int64(built))
}

// queryOnlyBackfillDB adapts a Queryer-only fake for the non-Beginner
// RunPass path: it implements ExecQueryer without Beginner. Methods are
// forwarded explicitly so the embedded fake's Beginner never promotes.
type queryOnlyBackfillDB struct {
	inner *fakeBackfillDB
}

var _ db.ExecQueryer = (*queryOnlyBackfillDB)(nil)

func (q *queryOnlyBackfillDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.inner.QueryContext(ctx, query, args...)
}

func (q *queryOnlyBackfillDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.inner.ExecContext(ctx, query, args...)
}

func TestFakeBackfillRowsAssignsScannedTypes(t *testing.T) {
	t.Parallel()

	rows := fakeBackfillRow("s", true, int64(7), 9)
	if !rows.Next() {
		t.Fatal("Next on one-row fake = false, want true")
	}
	var s string
	var b bool
	var n, m int64
	if err := rows.Scan(&s, &b, &n, &m); err != nil {
		t.Fatalf("Scan = %v, want nil", err)
	}
	if s != "s" || !b || n != 7 || m != 9 {
		t.Fatalf("Scan assigned (%q, %v, %d, %d), want (s, true, 7, 9)", s, b, n, m)
	}
	if rows.Next() {
		t.Fatal("second Next = true, want false")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("Err = %v, want nil", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("Close = %v, want nil", err)
	}
	if !rows.closed {
		t.Fatal("Close did not mark the fake rows closed")
	}
}

func TestFakeBackfillRowsScanRejectsMismatches(t *testing.T) {
	t.Parallel()

	rows := fakeBackfillRow("s")
	var n int64
	if err := rows.Scan(&n); err == nil {
		t.Fatal("Scan(string into *int64) = nil, want a type error")
	}
	if err := rows.Scan(); err == nil {
		t.Fatal("Scan with no destinations = nil, want an arity error")
	}
	empty := &fakeBackfillRows{}
	if err := empty.Scan(&n); err == nil {
		t.Fatal("Scan with no current row = nil, want an error")
	}
	scanFail := &fakeBackfillRows{data: [][]any{{"x"}}, scanErr: errFakeBackfillIO}
	scanFail.Next()
	var s string
	if err := scanFail.Scan(&s); !errors.Is(err, errFakeBackfillIO) {
		t.Fatalf("Scan = %v, want the scripted scan failure", err)
	}
	errRows := &fakeBackfillRows{queryErr: errFakeBackfillIO}
	if err := errRows.Err(); !errors.Is(err, errFakeBackfillIO) {
		t.Fatalf("Err = %v, want the scripted iteration failure", err)
	}
}
