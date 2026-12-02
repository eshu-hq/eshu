// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cache_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

type fakeRows struct {
	rows [][]any
	idx  int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch ptr := dest[i].(type) {
		case *string:
			*ptr = row[i].(string)
		case *int64:
			*ptr = row[i].(int64)
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type fakeExecResult struct{}

func (fakeExecResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeExecResult) RowsAffected() (int64, error) { return 1, nil }

type fakeReadTx struct {
	cacheRows       [][]any
	fullRows        [][]any
	ownedRows       [][]any
	volatileRows    [][]any
	queriesExecuted []string
}

func (f *fakeReadTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queriesExecuted = append(f.queriesExecuted, query)
	switch {
	case strings.HasPrefix(query, statements.RowCountCacheMarkerRead):
		return &fakeRows{rows: f.cacheRows}, nil
	case strings.HasPrefix(query, statements.RowCountCacheMarkerLiveContentFlags):
		return &fakeRows{}, nil
	case strings.HasPrefix(query, "-- retention: row count cache volatile arms"):
		return &fakeRows{rows: f.volatileRows}, nil
	case strings.HasPrefix(query, "-- retention: row count cache owned arms"):
		return &fakeRows{rows: f.ownedRows}, nil
	default:
		return &fakeRows{rows: f.fullRows}, nil
	}
}

type fakeFillBeginner struct {
	execErr    error
	execs      []string
	upsertArgs []any
	committed  bool
	rolledBack bool
}

func (b *fakeFillBeginner) Begin(context.Context) (db.Transaction, error) {
	return &fakeFillTx{parent: b}, nil
}

type fakeFillTx struct {
	parent *fakeFillBeginner
}

func (t *fakeFillTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query on fill tx")
}

func (t *fakeFillTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	t.parent.execs = append(t.parent.execs, query)
	if strings.HasPrefix(query, statements.RowCountCacheMarkerUpsert) {
		t.parent.upsertArgs = args
	}
	if t.parent.execErr != nil && !strings.HasPrefix(query, statements.RowCountCacheMarkerSetLockTimeout) {
		return nil, t.parent.execErr
	}
	return fakeExecResult{}, nil
}

func (t *fakeFillTx) Commit() error {
	t.parent.committed = true
	return nil
}

func (t *fakeFillTx) Rollback() error {
	t.parent.rolledBack = true
	return nil
}

func TestCountRowsSchemaVersionMismatchTriggersRecomputeAndFiltersStaleTables(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC()
	q := cache.NewQueries(sampleFullRowCountsQuery)

	t.Run("old __complete version misses and recomputes", func(t *testing.T) {
		t.Parallel()
		readTx := &fakeReadTx{
			cacheRows: [][]any{
				{"g1", statements.RowCountCacheEpochKey, int64(2)},
				{"g1", statements.RowCountCacheCompleteKey, int64(1)}, // legacy unversioned sentinel
				{"g1", "fact_records", int64(999)},
			},
			fullRows: [][]any{
				{"g1", "fact_records", int64(12)},
				{"g1", "fact_work_items", int64(3)},
				{"g1", "activation_obligations", int64(4)},
			},
		}
		fillDB := &fakeFillBeginner{}
		_, perGen, total, err := cache.CountRows(ctx, readTx, fillDB, q, []string{"g1"}, now)
		if err != nil {
			t.Fatalf("CountRows() error = %v", err)
		}
		if perGen["g1"]["fact_records"] != 12 || perGen["g1"]["fact_work_items"] != 3 || total != 19 {
			t.Fatalf("perGen=%v total=%d, want fact_records=12 fact_work_items=3 total=19", perGen["g1"], total)
		}
		if !fillDB.committed {
			t.Fatal("expected cache fill tx to commit")
		}
		// Ensure volatile tables were never written to cache and __complete carries SchemaVersion.
		writtenTables, _ := fillDB.upsertArgs[3].([]string)
		writtenCounts, _ := fillDB.upsertArgs[4].([]int64)
		completeIdx := slices.Index(writtenTables, statements.RowCountCacheCompleteKey)
		if completeIdx < 0 || writtenCounts[completeIdx] != q.SchemaVersion {
			t.Fatalf("written __complete = (%d, %v), want SchemaVersion=%d", completeIdx, writtenCounts, q.SchemaVersion)
		}
		for _, forbidden := range []string{"fact_work_items", "activation_obligations"} {
			if slices.Contains(writtenTables, forbidden) {
				t.Fatalf("volatile table %q must never be written to cache: %v", forbidden, writtenTables)
			}
		}
	})

	t.Run("matching SchemaVersion hits cache, queries volatile live, and filters stale table names", func(t *testing.T) {
		t.Parallel()
		readTx := &fakeReadTx{
			cacheRows: [][]any{
				{"g1", statements.RowCountCacheEpochKey, int64(0)},
				{"g1", statements.RowCountCacheCompleteKey, q.SchemaVersion},
				{"g1", "fact_records", int64(42)},
				{"g1", "retired_old_table_name", int64(777)}, // must be filtered out
			},
			volatileRows: [][]any{
				{"g1", "fact_work_items", int64(5)},
				{"g1", "activation_obligations", int64(2)},
			},
		}
		fillDB := &fakeFillBeginner{}
		totals, perGen, total, err := cache.CountRows(ctx, readTx, fillDB, q, []string{"g1"}, now)
		if err != nil {
			t.Fatalf("CountRows() error = %v", err)
		}
		if perGen["g1"]["fact_records"] != 42 || perGen["g1"]["fact_work_items"] != 5 || perGen["g1"]["activation_obligations"] != 2 {
			t.Fatalf("unexpected hit perGen: %v", perGen["g1"])
		}
		if _, leaked := perGen["g1"]["retired_old_table_name"]; leaked {
			t.Fatalf("stale cached table name leaked into perGen: %v", perGen["g1"])
		}
		if totals["retired_old_table_name"] != 0 || total != 49 {
			t.Fatalf("totals=%v total=%d, want total=49 without retired_old_table_name", totals, total)
		}
		if len(fillDB.execs) != 0 {
			t.Fatalf("cache hit must not write to fillDB, got %d execs", len(fillDB.execs))
		}
	})
}

func TestCountRowsBestEffortFillSkipsLockErrorsAndNilBeginner(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC()
	q := cache.NewQueries(sampleFullRowCountsQuery)

	for _, tc := range []struct {
		name           string
		fillDB         *fakeFillBeginner
		wantRolledBack bool
	}{
		{name: "nil beginner", fillDB: nil},
		{name: "lock_timeout 55P03", fillDB: &fakeFillBeginner{execErr: &pgconn.PgError{Code: "55P03"}}, wantRolledBack: true},
		{name: "deadlock 40P01", fillDB: &fakeFillBeginner{execErr: &pgconn.PgError{Code: "40P01"}}, wantRolledBack: true},
		{name: "statement_timeout 57014", fillDB: &fakeFillBeginner{execErr: &pgconn.PgError{Code: "57014"}}, wantRolledBack: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			readTx := &fakeReadTx{
				fullRows: [][]any{{"g1", "fact_records", int64(7)}},
			}
			var beginner db.Beginner
			if tc.fillDB != nil {
				beginner = tc.fillDB
			}
			_, perGen, total, err := cache.CountRows(ctx, readTx, beginner, q, []string{"g1"}, now)
			if err != nil {
				t.Fatalf("CountRows() error = %v, want nil (best-effort fill skip)", err)
			}
			if perGen["g1"]["fact_records"] != 7 || total != 7 {
				t.Fatalf("perGen=%v total=%d, want fact_records=7 total=7", perGen["g1"], total)
			}
			if tc.wantRolledBack && !tc.fillDB.rolledBack {
				t.Fatalf("expected fill transaction to roll back synchronously on %s", tc.name)
			}
		})
	}
}
