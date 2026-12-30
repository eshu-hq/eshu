// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubCountRows struct {
	hasRow    bool
	nextCalls int
	val       int64
	scanErr   error
	rowsErr   error
}

func (r *stubCountRows) Next() bool {
	r.nextCalls++
	return r.hasRow && r.nextCalls == 1
}

func (r *stubCountRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) == 1 {
		if ptr, ok := dest[0].(*int64); ok {
			*ptr = r.val
		}
	}
	return nil
}

func (r *stubCountRows) Err() error   { return r.rowsErr }
func (r *stubCountRows) Close() error { return nil }

type stubExecResult struct {
	affected int64
	err      error
}

func (r stubExecResult) LastInsertId() (int64, error) { return 0, nil }
func (r stubExecResult) RowsAffected() (int64, error) { return r.affected, r.err }

type countFakeDB struct {
	rows    db.Rows
	qErr    error
	execRes sql.Result
	execErr error
}

func (d countFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return d.execRes, d.execErr
}

func (d countFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return d.rows, d.qErr
}

type countFakeTx struct {
	countFakeDB
}

func (countFakeTx) Commit() error   { return nil }
func (countFakeTx) Rollback() error { return nil }

func TestQueryTerminalMatchCountPaths(t *testing.T) {
	t.Parallel()

	qErr := errors.New("query boom")
	if _, err := QueryTerminalMatchCount(context.Background(), countFakeDB{qErr: qErr}, "op", "SELECT 1"); !errors.Is(err, qErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, qErr)
	}

	scanErr := errors.New("scan boom")
	if _, err := QueryTerminalMatchCount(context.Background(), countFakeDB{rows: &stubCountRows{hasRow: true, scanErr: scanErr}}, "op", "SELECT 1"); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}

	rowsErr := errors.New("rows boom")
	if _, err := QueryTerminalMatchCount(context.Background(), countFakeDB{rows: &stubCountRows{hasRow: true, val: 3, rowsErr: rowsErr}}, "op", "SELECT 1"); !errors.Is(err, rowsErr) {
		t.Fatalf("rows error = %v, want wrapped %v", err, rowsErr)
	}

	got, err := QueryTerminalMatchCount(context.Background(), countFakeDB{rows: &stubCountRows{hasRow: true, val: 7}}, "op", "SELECT 1")
	if err != nil || got != 7 {
		t.Fatalf("got = (%d, %v), want (7, nil)", got, err)
	}
}

func TestScanSingleCountPaths(t *testing.T) {
	t.Parallel()

	qErr := errors.New("fence query boom")
	if _, err := ScanSingleCount(context.Background(), countFakeTx{countFakeDB: countFakeDB{qErr: qErr}}, "SELECT 1", []string{"s"}); !errors.Is(err, qErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, qErr)
	}

	rowsErr := errors.New("fence rows boom")
	if _, err := ScanSingleCount(context.Background(), countFakeTx{countFakeDB: countFakeDB{rows: &stubCountRows{hasRow: false, rowsErr: rowsErr}}}, "SELECT 1", []string{"s"}); !errors.Is(err, rowsErr) {
		t.Fatalf("no-row rowsErr = %v, want wrapped %v", err, rowsErr)
	}

	if _, err := ScanSingleCount(context.Background(), countFakeTx{countFakeDB: countFakeDB{rows: &stubCountRows{hasRow: false}}}, "SELECT 1", []string{"s"}); err == nil {
		t.Fatal("empty rows returned nil error, want error")
	}

	scanErr := errors.New("fence scan boom")
	if _, err := ScanSingleCount(context.Background(), countFakeTx{countFakeDB: countFakeDB{rows: &stubCountRows{hasRow: true, scanErr: scanErr}}}, "SELECT 1", []string{"s"}); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}

	got, err := ScanSingleCount(context.Background(), countFakeTx{countFakeDB: countFakeDB{rows: &stubCountRows{hasRow: true, val: 4}}}, "SELECT 1", []string{"s"})
	if err != nil || got != 4 {
		t.Fatalf("got = (%d, %v), want (4, nil)", got, err)
	}
}

func TestStampRetirementReadmittedPaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	execErr := errors.New("exec boom")
	won, err := StampRetirementReadmitted(context.Background(), countFakeDB{execErr: execErr}, "rr_1", now)
	if won || !errors.Is(err, execErr) {
		t.Fatalf("exec error = (%v, %v), want (false, wrapped %v)", won, err, execErr)
	}

	rowsErr := errors.New("rows affected boom")
	won, err = StampRetirementReadmitted(context.Background(), countFakeDB{execRes: stubExecResult{err: rowsErr}}, "rr_1", now)
	if won || !errors.Is(err, rowsErr) {
		t.Fatalf("rows affected error = (%v, %v), want (false, wrapped %v)", won, err, rowsErr)
	}

	won, err = StampRetirementReadmitted(context.Background(), countFakeDB{execRes: stubExecResult{affected: 0}}, "rr_1", now)
	if err != nil || won {
		t.Fatalf("affected=0 got (%v, %v), want (false, nil)", won, err)
	}

	won, err = StampRetirementReadmitted(context.Background(), countFakeDB{execRes: stubExecResult{affected: 1}}, "rr_1", now)
	if err != nil || !won {
		t.Fatalf("affected=1 got (%v, %v), want (true, nil)", won, err)
	}
}

// TestCanonicalGoRepositoryIDPattern pins the exact canonical repository ID
// shape: "repository:r_" plus exactly 8 lowercase hex digits, anchored at
// both ends so near-miss IDs never reach a go-reachability scope.
func TestCanonicalGoRepositoryIDPattern(t *testing.T) {
	t.Parallel()

	for _, id := range []string{
		"repository:r_0123abcd",
		"repository:r_00000000",
		"repository:r_ffffffff",
		"repository:r_deadbeef",
	} {
		if !CanonicalGoRepositoryIDPattern.MatchString(id) {
			t.Errorf("CanonicalGoRepositoryIDPattern should match %q", id)
		}
	}
	for _, id := range []string{
		"",
		"repository:r_0123abc",   // 7 digits: too short
		"repository:r_0123abcde", // 9 digits: too long
		"repository:r_0123ABCD",  // uppercase hex
		"repository:r_0123abcg",  // non-hex digit
		"repository:0123abcd",    // missing r_ marker
		"repo:r_0123abcd",        // wrong prefix
		"repository:r_0123abcd/extra",
		" repository:r_0123abcd", // leading space: anchors must hold
		"repository:r_0123abcd ", // trailing space: anchors must hold
		"https://example.com/repository:r_0123abcd",
	} {
		if CanonicalGoRepositoryIDPattern.MatchString(id) {
			t.Errorf("CanonicalGoRepositoryIDPattern should not match %q", id)
		}
	}
}
