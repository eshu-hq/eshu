// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
)

type fakeQueryCall struct {
	query string
	args  []any
}

type fakeExecCall struct {
	query string
	args  []any
}

type fakeExecQueryer struct {
	mu              sync.Mutex
	execs           []fakeExecCall
	execErrors      []error
	execResults     []sql.Result
	queries         []fakeQueryCall
	queryResponses  []queueFakeRows
	recordCallOrder bool
	callOrder       []string
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "exec:"+query)
	}
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "query:"+query)
	}
	f.queries = append(f.queries, fakeQueryCall{query: query, args: append([]any(nil), args...)})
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

func (f *fakeExecQueryer) Begin(context.Context) (db.Transaction, error) {
	return &fakeTransaction{owner: f}, nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &fakeTransaction{owner: f}, nil
}

type fakeBeginnerExecQueryer struct {
	fakeExecQueryer
	beginErr   error
	commitErr  error
	committed  bool
	rolledBack bool
}

func (f *fakeBeginnerExecQueryer) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeTransaction{owner: &f.fakeExecQueryer, beginner: f}, nil
}

type fakeTransaction struct {
	owner    *fakeExecQueryer
	beginner *fakeBeginnerExecQueryer
}

func (tx *fakeTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.owner.ExecContext(ctx, query, args...)
}

func (tx *fakeTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.owner.QueryContext(ctx, query, args...)
}

func (tx *fakeTransaction) Commit() error {
	if tx.beginner != nil {
		if tx.beginner.commitErr != nil {
			return tx.beginner.commitErr
		}
		tx.beginner.committed = true
	}
	return nil
}

func (tx *fakeTransaction) Rollback() error {
	if tx.beginner != nil {
		tx.beginner.rolledBack = true
	}
	return nil
}

type fakeQueryer struct {
	responses []fakeRows
	queries   []string
	args      [][]any
}

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if len(q.responses) == 0 {
		if query == semanticQueueDepthQuery || query == semanticQueueOldestAgeQuery {
			return &fakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	rows := q.responses[0]
	q.responses = q.responses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

type fakeRows struct {
	rows  [][]any
	err   error
	index int
}

func (r *fakeRows) Next() bool { return r.index < len(r.rows) }
func (r *fakeRows) Scan(dest ...any) error {
	rows := queueFakeRows{rows: r.rows, index: r.index}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	r.index++
	return nil
}
func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool { return r.index < len(r.rows) }
func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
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
			switch value := row[i].(type) {
			case int:
				*target = value
			case int64:
				*target = int(value)
			default:
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
		case *int64:
			switch value := row[i].(type) {
			case int64:
				*target = value
			case int:
				*target = int64(value)
			default:
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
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
				return fmt.Errorf("row[%d] type = %T, want sql.NullString", i, row[i])
			}
		case *sql.NullTime:
			switch value := row[i].(type) {
			case sql.NullTime:
				*target = value
			case time.Time:
				*target = sql.NullTime{Time: value, Valid: true}
			case nil:
				*target = sql.NullTime{}
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
		case *sql.NullInt64:
			value, ok := row[i].(sql.NullInt64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64", i, row[i])
			}
			*target = value
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}
func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }
