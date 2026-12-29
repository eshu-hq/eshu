// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// This file carries the test-only doubles the tfstate family moved with
// from the postgres root (issue #8361). They mirror the root's
// work_queue_lifecycle_test.go fakes pared down to what this family's tests
// stage: a FIFO response queue plus query recording. The root fake's
// backfill/content routing is intentionally absent — no tfstate fixture
// stages those queries.

// fakeExecQueryer answers QueryContext from a staged FIFO queue and records
// every call for SQL-shape assertions. A query with no staged response is
// an error, so a test that issues a query it did not stage fails loudly.
type fakeExecQueryer struct {
	mu             sync.Mutex
	execs          []fakeExecCall
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
	// execErr, when non-nil, fails every ExecContext call. Tests that need
	// per-call exec outcomes use their own double instead of this shared fake.
	execErr error
}

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query string
	args  []any
}

func (f *fakeExecQueryer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if f.execErr != nil {
		return nil, f.execErr
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if len(f.queryResponses) == 0 {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

// queueFakeRows is one staged query response: rows of column values, or err
// to fail the query. Mirrors the root fake's row type so fixtures moved
// unchanged.
type queueFakeRows struct {
	rows [][]any
	err  error
	// iterErr surfaces from Err after iteration, covering iteration-failure
	// paths without a query error.
	iterErr error
	index   int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

// Scan fills dest from the current row. Like a real result set, the cursor
// moves past a row whose scan failed, so a caller that ignored the error would
// see the next row (or the end) instead of looping on the same one forever.
func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.index
	err := r.scanRow(dest...)
	if err != nil && r.index == row {
		r.index++
	}
	return err
}

func (r *queueFakeRows) scanRow(dest ...any) error {
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}

	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			switch value := row[i].(type) {
			case sql.NullString:
				*target = value
			case string:
				*target = sql.NullString{String: value, Valid: true}
			case nil:
				*target = sql.NullString{}
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullString, string, or nil", i, row[i])
			}
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		case *sql.NullInt64:
			switch value := row[i].(type) {
			case sql.NullInt64:
				*target = value
			case int64:
				*target = sql.NullInt64{Int64: value, Valid: true}
			case nil:
				*target = sql.NullInt64{}
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64, int64, or nil", i, row[i])
			}
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}

	r.index++
	return nil
}

func (r *queueFakeRows) Err() error { return r.iterErr }

func (r *queueFakeRows) Close() error { return nil }

// Row padding for the fakes above is fixtures.PadQueueFakeRow (issue
// #8552): the reducer-claim branches are no-ops for tfstate shapes but keep
// Scan byte-faithful to the root fake through the single shared copy.

// tfstateSQLDB adapts a *sql.DB to db.Queryer for the family's live-Postgres
// tests. It replaces the root's SQLDB adapter, which stays in the parent
// package with the rest of the ingestion write path.
type tfstateSQLDB struct {
	db *sql.DB
}

func (s tfstateSQLDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

// applyTFStateBaselineForTest applies the non-PublicOnly v1 baseline
// (001+003) once to an isolated-schema database. Wave 2A squash: the
// per-file migration definitions these fixtures used to stitch minimal
// schemas from no longer exist; the baseline is idempotent and applies
// under any search_path.
func applyTFStateBaselineForTest(tb testing.TB, ctx context.Context, db *sql.DB) {
	tb.Helper()
	// Install pg_trgm in public and widen the session search_path to reach
	// it: the baseline's own CREATE EXTENSION would land in the first
	// isolated schema and vanish on DROP, and schema-only search_paths
	// cannot resolve gin_trgm_ops from public.
	var currentSchema string
	if err := db.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err != nil {
		tb.Fatalf("read current_schema: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		tb.Fatalf("begin pg_trgm install: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", int64(7260006809)); err != nil {
		tb.Fatalf("lock pg_trgm install: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		tb.Fatalf("install pg_trgm: %v", err)
	}
	if err := tx.Commit(); err != nil {
		tb.Fatalf("commit pg_trgm install: %v", err)
	}
	if _, err := db.ExecContext(ctx, "SET search_path TO "+currentSchema+", public"); err != nil {
		tb.Fatalf("widen search_path: %v", err)
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := db.ExecContext(ctx, def.SQL); err != nil {
			tb.Fatalf("apply baseline %s: %v", def.Name, err)
		}
	}
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range migrations.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// baselineStatementsForTest returns the non-PublicOnly baseline
// statements for exec fixtures that used to stitch minimal schemas from
// individual pre-squash migration files.
