// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestFenceHolderStatementRunsAfterTheDetachWithNoReadinessProbe pins the
// holder read's place after #12921 retired the supports readiness gate: no
// statement probes readiness, and the holder statement runs once, right after
// the detach and the supersede, before the reopens.
func TestFenceHolderStatementRunsAfterTheDetachWithNoReadinessProbe(t *testing.T) {
	t.Parallel()

	database := &fakeFenceDB{holders: []string{"holder-a", "holder-b"}}
	result, err := database.store().FenceStaleGoEvidence(t.Context(), testFences[:1], fenceTestNow)
	if err != nil || result.Fenced != 1 || result.HoldersReopened != 2 {
		t.Fatalf("result = %+v, err = %v, want 1 fenced and 2 holders", result, err)
	}
	detach := slices.Index(database.statements, fenceDetachPointerQuery)
	if detach < 0 {
		t.Fatalf("statements = %q, want the detach", database.statements)
	}
	if got, want := slices.Index(database.statements, fenceTestHolderStatement), detach+2; got != want {
		t.Fatalf("holder statement at %d, want %d (detach, supersede, then the holder statement): %q", got, want, database.statements)
	}
}

// TestHolderStatementShape pins the holder statement after #12921: it selects
// holder scope ids only, binds the repository as $1 and the fenced scope as
// $2, and carries no readiness predicate.
func TestHolderStatementShape(t *testing.T) {
	t.Parallel()

	statement := HolderStatement()
	if !strings.HasPrefix(statement, "SELECT holder.scope_id") {
		t.Fatalf("statement does not select holder scope ids: %s", statement)
	}
	for _, want := range []string{"support.repository_id = $1", "support.scope_id <> $2"} {
		if !strings.Contains(statement, want) {
			t.Fatalf("statement lacks %q: %s", want, statement)
		}
	}
	if strings.Contains(statement, "$3") || strings.Contains(statement, "ready") {
		t.Fatalf("statement still carries a readiness predicate slot: %s", statement)
	}
}

type scanErrRows struct {
	err  error
	done bool
}

func (r *scanErrRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}
func (r *scanErrRows) Scan(...any) error { return r.err }
func (r *scanErrRows) Err() error        { return nil }
func (r *scanErrRows) Close() error      { return nil }

type scanErrTx struct{ err error }

func (t *scanErrTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (t *scanErrTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &scanErrRows{err: t.err}, nil
}

func (t *scanErrTx) QueryRowContext(context.Context, string, ...any) db.Row { return nil }
func (t *scanErrTx) Commit() error                                          { return nil }
func (t *scanErrTx) Rollback() error                                        { return nil }

func TestReadHolderScopesWrapsScanError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("corrupt holder row")
	_, err := readHolderScopes(t.Context(), &scanErrTx{err: sentinel}, "repo:a", "scope:a")
	if !errors.Is(err, sentinel) {
		t.Fatalf("readHolderScopes() error = %v, want wrapped %v", err, sentinel)
	}
}
