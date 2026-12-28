// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return nil }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

type fakeReducerDB struct{}

func (*fakeReducerDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (*fakeReducerDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return emptyRows{}, nil
}

type refusingDatabase struct{ t *testing.T }

func (d refusingDatabase) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	d.t.Fatalf("switch off, but queried: %s", query)
	return nil, nil
}

func (d refusingDatabase) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	d.t.Fatalf("switch off, but executed: %s", query)
	return nil, nil
}

func (d refusingDatabase) Begin(context.Context) (db.Transaction, error) {
	d.t.Fatal("switch off, but began a transaction")
	return nil, nil
}

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

type stubCypherReader struct{}

func (stubCypherReader) QueryCypherExists(_ context.Context, _ string, _ map[string]any) (bool, error) {
	return false, nil
}

func (stubCypherReader) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (stubCypherReader) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}
