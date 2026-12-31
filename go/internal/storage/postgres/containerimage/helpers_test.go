// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

type supportLoaderFakeRows struct {
	rows     [][]any
	idx      int
	queryErr error
	scanErr  error
	rowsErr  error
}

func (r *supportLoaderFakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *supportLoaderFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest count %d != row len %d", len(dest), len(row))
	}
	for i := range dest {
		if err := assignFakeScanValue(dest[i], row[i]); err != nil {
			return fmt.Errorf("scan col %d: %w", i, err)
		}
	}
	return nil
}

func (r *supportLoaderFakeRows) Err() error   { return r.rowsErr }
func (r *supportLoaderFakeRows) Close() error { return nil }

func assignFakeScanValue(dest any, val any) error {
	switch target := dest.(type) {
	case *string:
		if val == nil {
			*target = ""
			return nil
		}
		v, ok := val.(string)
		if !ok {
			return fmt.Errorf("got %T, want string", val)
		}
		*target = v
		return nil
	case *int64:
		v, ok := val.(int64)
		if !ok {
			return fmt.Errorf("got %T, want int64", val)
		}
		*target = v
		return nil
	case *bool:
		v, ok := val.(bool)
		if !ok {
			return fmt.Errorf("got %T, want bool", val)
		}
		*target = v
		return nil
	case *[]byte:
		if val == nil {
			*target = nil
			return nil
		}
		v, ok := val.([]byte)
		if !ok {
			return fmt.Errorf("got %T, want []byte", val)
		}
		*target = append([]byte(nil), v...)
		return nil
	case *sql.NullTime:
		switch v := val.(type) {
		case nil:
			*target = sql.NullTime{}
		case sql.NullTime:
			*target = v
		default:
			return fmt.Errorf("got %T, want sql.NullTime", val)
		}
		return nil
	default:
		if s, ok := dest.(interface{ Scan(any) error }); ok {
			return s.Scan(val)
		}
		// Handle *time.Time via interface check to avoid importing time here.
		if assignTimePtr(dest, val) {
			return nil
		}
		return fmt.Errorf("unsupported scan dest %T for value %T", dest, val)
	}
}

type supportLoaderFakeDB struct {
	mu             sync.Mutex
	queryResponses []supportLoaderFakeRows
	commitCalls    int
	rollbackCalls  int
}

func (f *supportLoaderFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (f *supportLoaderFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queryResponses) == 0 {
		return &supportLoaderFakeRows{}, nil
	}
	next := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if next.queryErr != nil {
		return nil, next.queryErr
	}
	return &next, nil
}

func (f *supportLoaderFakeDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &supportLoaderFakeTx{parent: f}, nil
}

type supportLoaderFakeTx struct {
	parent *supportLoaderFakeDB
}

func (tx *supportLoaderFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *supportLoaderFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *supportLoaderFakeTx) Commit() error {
	tx.parent.mu.Lock()
	tx.parent.commitCalls++
	tx.parent.mu.Unlock()
	return nil
}

func (tx *supportLoaderFakeTx) Rollback() error {
	tx.parent.mu.Lock()
	tx.parent.rollbackCalls++
	tx.parent.mu.Unlock()
	return nil
}
