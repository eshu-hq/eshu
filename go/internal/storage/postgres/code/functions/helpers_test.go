// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package functions

import (
	"context"
	"database/sql"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

type recordedExecCall struct {
	query string
	args  []any
}

type recordingExecQueryer struct {
	beginCalls int
	execs      []recordedExecCall
	queries    []recordedExecCall
	queryRows  []db.Rows
}

func (r *recordingExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execs = append(r.execs, recordedExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	return fake.Result{}, nil
}

func (r *recordingExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r.queries = append(r.queries, recordedExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	if len(r.queryRows) > 0 {
		rows := r.queryRows[0]
		r.queryRows = r.queryRows[1:]
		return rows, nil
	}
	return &fake.Rows{}, nil
}

func (r *recordingExecQueryer) Begin(context.Context) (db.Transaction, error) {
	r.beginCalls++
	return recordingTx{parent: r}, nil
}

type recordingTx struct {
	parent *recordingExecQueryer
}

func (t recordingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.parent.ExecContext(ctx, query, args...)
}

func (t recordingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.parent.QueryContext(ctx, query, args...)
}

func (recordingTx) Commit() error   { return nil }
func (recordingTx) Rollback() error { return nil }
