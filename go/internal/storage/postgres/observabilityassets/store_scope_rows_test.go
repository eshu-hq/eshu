// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// boolRows yields one boolean row, or none when empty is set.
type boolRows struct {
	value bool
	empty bool
	read  bool
}

func (r *boolRows) Next() bool {
	if r.empty || r.read {
		return false
	}
	r.read = true
	return true
}

func (r *boolRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.value
	return nil
}

func (r *boolRows) Err() error   { return nil }
func (r *boolRows) Close() error { return nil }

// scopeRowsQueryer records the probe query and answers it.
type scopeRowsQueryer struct {
	query string
	args  []any
	rows  *boolRows
	err   error
}

func (q *scopeRowsQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (q *scopeRowsQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.query, q.args = query, args
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

// TestStoreScopeHasRows is S1 (#12436): the probe sends scopeHasRowsSQL with
// the trimmed scope id, returns the EXISTS answer, wraps query errors, and
// rejects a blank scope id without querying.
func TestStoreScopeHasRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, want := range []bool{true, false} {
		q := &scopeRowsQueryer{rows: &boolRows{value: want}}
		got, err := NewStore(q).ScopeHasRows(ctx, "  scope-a  ")
		if err != nil || got != want {
			t.Fatalf("ScopeHasRows() = %v, %v; want %v, nil", got, err, want)
		}
		if q.query != scopeHasRowsSQL || !reflect.DeepEqual(q.args, []any{"scope-a"}) {
			t.Fatalf("query = %q args = %#v, want scopeHasRowsSQL [scope-a]", q.query, q.args)
		}
	}

	boom := errors.New("connection reset")
	if _, err := NewStore(&scopeRowsQueryer{err: boom}).ScopeHasRows(ctx, "scope-a"); !errors.Is(err, boom) {
		t.Fatalf("ScopeHasRows() error = %v, want wrapped %v", err, boom)
	}
	if _, err := NewStore(&scopeRowsQueryer{rows: &boolRows{empty: true}}).ScopeHasRows(ctx, "scope-a"); err == nil {
		t.Fatal("ScopeHasRows() with no result row error = nil, want error")
	}
	blank := &scopeRowsQueryer{rows: &boolRows{value: true}}
	if _, err := NewStore(blank).ScopeHasRows(ctx, "  "); err == nil || blank.query != "" {
		t.Fatalf("ScopeHasRows(blank) error = %v query = %q, want error and no query", err, blank.query)
	}
	var nilStore *Store
	if _, err := nilStore.ScopeHasRows(ctx, "scope-a"); err == nil {
		t.Fatal("nil Store ScopeHasRows() error = nil, want error")
	}
}
