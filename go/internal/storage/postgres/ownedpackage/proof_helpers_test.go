// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	_ = prefix
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin := postgresproof.DisposableAdminDSN(t, dsn)
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		exec := pgshared.SQLDB{DB: database}
		for _, def := range migrations.BootstrapDefinitions() {
			if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
				return fmt.Errorf("apply bootstrap schema %s: %w", def.Name, err)
			}
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

func assertAllEightFactRecordPartitionsMatchesCanonical(t *testing.T) {
	t.Helper()
	distinct := make(map[string]struct{}, len(testfixtures.FactRecordPartitions))
	for _, family := range facts.AllFactKindDomainFamilies() {
		distinct[string(family)] = struct{}{}
	}
	got := make([]string, 0, len(distinct))
	for family := range distinct {
		got = append(got, family)
	}
	slices.Sort(got)

	want := slices.Clone(testfixtures.FactRecordPartitions)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("FactRecordPartitions = %v does not match distinct facts.AllFactKindDomainFamilies() = %v", want, got)
	}
}

func deltaOverlayBaseBindingViolations(derived string) []string {
	var violations []string
	branches := factoverlay.CountFactBranches(derived)
	if got := strings.Count(derived, "AND fact.generation_id = ANY($"); got != branches {
		violations = append(violations, fmt.Sprintf("%d generation_id restrictions for %d fact branches", got, branches))
	}
	if strings.Contains(derived, "fact.scope_id = ANY(") {
		violations = append(violations, "binds a scope_id array")
	}
	return violations
}

type overlayCountingQueryer struct {
	pgshared.SQLDB
	queries []string
}

func (q *overlayCountingQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return q.SQLDB.QueryContext(ctx, query, args...)
}

type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return fmt.Errorf("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("fake rows scan: got %d dests for %d cols", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			if v, ok := row[i].(string); ok {
				*target = v
			}
		case *bool:
			if v, ok := row[i].(bool); ok {
				*target = v
			}
		case *[]byte:
			if v, ok := row[i].([]byte); ok {
				*target = v
			}
		case *sql.NullString:
			switch v := row[i].(type) {
			case string:
				*target = sql.NullString{String: v, Valid: true}
			case sql.NullString:
				*target = v
			case nil:
				*target = sql.NullString{}
			}
		case *sql.NullBool:
			switch v := row[i].(type) {
			case bool:
				*target = sql.NullBool{Bool: v, Valid: true}
			case sql.NullBool:
				*target = v
			case nil:
				*target = sql.NullBool{}
			}
		case *sql.NullInt64:
			switch v := row[i].(type) {
			case int64:
				*target = sql.NullInt64{Int64: v, Valid: true}
			case int:
				*target = sql.NullInt64{Int64: int64(v), Valid: true}
			case sql.NullInt64:
				*target = v
			case nil:
				*target = sql.NullInt64{}
			}
		case *int64:
			switch v := row[i].(type) {
			case int64:
				*target = v
			case int:
				*target = int64(v)
			}
		case *time.Time:
			if v, ok := row[i].(time.Time); ok {
				*target = v
			}
		default:
			return fmt.Errorf("fake rows scan: unsupported dest %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

type fakeExecQueryer struct {
	mu                               sync.Mutex
	queries                          []fakeQueryCall
	queryResponses                   []queueFakeRows
	beginReadOnlyRepeatableReadCalls int
	transactionQueryCalls            int
	transactionCommitCalls           int
	transactionRollbackCalls         int
	beginReadOnlyRepeatableReadErr   error
	transactionCommitErr             error
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := fakeQueryCall{query: query}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			args = args[1:]
		}
	}
	call.args = args
	f.queries = append(f.queries, call)
	if len(f.queryResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	next := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if next.err != nil {
		return nil, next.err
	}
	return &next, nil
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return fakeExecResult{}, nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(_ context.Context) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeOverlayTx{parent: f}, nil
}

type fakeExecResult struct{}

func (fakeExecResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeExecResult) RowsAffected() (int64, error) { return 0, nil }

type fakeOverlayTx struct {
	parent *fakeExecQueryer
}

func (t *fakeOverlayTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	t.parent.mu.Lock()
	t.parent.transactionQueryCalls++
	t.parent.mu.Unlock()
	return t.parent.QueryContext(ctx, query, args...)
}

func (t *fakeOverlayTx) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return fakeExecResult{}, nil
}

func (t *fakeOverlayTx) Commit() error {
	t.parent.mu.Lock()
	defer t.parent.mu.Unlock()
	t.parent.transactionCommitCalls++
	return t.parent.transactionCommitErr
}

func (t *fakeOverlayTx) Rollback() error {
	t.parent.mu.Lock()
	defer t.parent.mu.Unlock()
	t.parent.transactionRollbackCalls++
	return nil
}
