// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type nvdControlQueryer struct {
	results  []db.Rows
	queryErr error
}

func (q *nvdControlQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (q *nvdControlQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	if len(q.results) == 0 {
		return &nvdControlRows{}, nil
	}
	r := q.results[0]
	q.results = q.results[1:]
	return r, nil
}

type nvdControlRows struct {
	rows [][]any
	idx  int
}

func (r *nvdControlRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *nvdControlRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			*d = row[i].(sql.NullString)
		case *sql.NullBool:
			*d = row[i].(sql.NullBool)
		case *sql.NullTime:
			*d = row[i].(sql.NullTime)
		case *sql.NullInt64:
			*d = row[i].(sql.NullInt64)
		}
	}
	return nil
}

func (r *nvdControlRows) Err() error   { return nil }
func (r *nvdControlRows) Close() error { return nil }

func TestPostgresStoreNVDBaselineControlAdapter(t *testing.T) {
	t.Parallel()

	if got := (&postgresStore{}).NVDBaselineControlStore(); got != nil {
		t.Fatalf("nil database NVDBaselineControlStore() = %v, want nil", got)
	}

	now := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	pausedRow := []any{
		sql.NullString{String: "run-1", Valid: true},
		sql.NullBool{Bool: true, Valid: true},
		sql.NullTime{Time: now, Valid: true},
		sql.NullTime{},
		sql.NullString{String: "soak", Valid: true},
		sql.NullString{String: "alice", Valid: true},
		sql.NullInt64{Int64: 1, Valid: true},
		sql.NullTime{Time: now, Valid: true},
	}
	resumedRow := []any{
		sql.NullString{String: "run-1", Valid: true},
		sql.NullBool{Bool: false, Valid: true},
		sql.NullTime{Time: now, Valid: true},
		sql.NullTime{Time: now.Add(time.Hour), Valid: true},
		sql.NullString{String: "clear", Valid: true},
		sql.NullString{String: "bob", Valid: true},
		sql.NullInt64{Int64: 2, Valid: true},
		sql.NullTime{Time: now.Add(time.Hour), Valid: true},
	}

	q := &nvdControlQueryer{
		results: []db.Rows{
			&nvdControlRows{rows: [][]any{pausedRow}},
			&nvdControlRows{rows: [][]any{pausedRow}},
			&nvdControlRows{rows: [][]any{resumedRow}},
		},
	}
	adapter := (&postgresStore{database: q}).NVDBaselineControlStore()
	if adapter == nil {
		t.Fatal("NVDBaselineControlStore() = nil, want adapter")
	}

	got, changed, err := adapter.PauseNVDBaseline(context.Background(), "run-1", "soak", "alice")
	if err != nil || !changed || !got.Paused || got.Revision != 1 || got.Actor != "alice" {
		t.Fatalf("PauseNVDBaseline = (%+v, changed=%v, err=%v)", got, changed, err)
	}

	readRow, found, err := adapter.ReadNVDBaselineControl(context.Background(), "run-1")
	if err != nil || !found || !readRow.Paused {
		t.Fatalf("ReadNVDBaselineControl = (%+v, found=%v, err=%v)", readRow, found, err)
	}

	resumed, changed, err := adapter.ResumeNVDBaseline(context.Background(), "run-1", "clear", "bob")
	if err != nil || !changed || resumed.Paused || resumed.Revision != 2 || resumed.Actor != "bob" {
		t.Fatalf("ResumeNVDBaseline = (%+v, changed=%v, err=%v)", resumed, changed, err)
	}

	wantErr := errors.New("db down")
	errAdapter := (&postgresStore{database: &nvdControlQueryer{queryErr: wantErr}}).NVDBaselineControlStore()
	if _, _, err := errAdapter.ReadNVDBaselineControl(context.Background(), "run-1"); !errors.Is(err, wantErr) {
		t.Fatalf("ReadNVDBaselineControl(err) = %v, want %v", err, wantErr)
	}
}
