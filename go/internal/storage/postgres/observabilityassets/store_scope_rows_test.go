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

// probeRows yields one (has_rows, active_generation_id) row, or none when
// empty is set.
type probeRows struct {
	has    bool
	active sql.NullString
	empty  bool
	read   bool
}

func (r *probeRows) Next() bool {
	if r.empty || r.read {
		return false
	}
	r.read = true
	return true
}

func (r *probeRows) Scan(dest ...any) error {
	if len(dest) != 2 {
		return errors.New("probe scan wants 2 destinations")
	}
	*dest[0].(*bool) = r.has
	*dest[1].(*sql.NullString) = r.active
	return nil
}

func (r *probeRows) Err() error   { return nil }
func (r *probeRows) Close() error { return nil }

// scopeRowsQueryer records the probe query and answers it.
type scopeRowsQueryer struct {
	query string
	args  []any
	rows  *probeRows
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

// TestStoreProbeScope is S1 (#12436): the probe sends scopeProbeSQL with the
// trimmed scope id, returns the EXISTS answer plus the scope's active
// generation, marks the probed generation superseded exactly when a
// different generation is active (the ReplaceScopeGeneration rule), wraps
// query errors, and rejects a blank scope or generation id without querying.
func TestStoreProbeScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name string
		rows probeRows
		want ScopeProbe
	}{
		{name: "rows, own generation active", rows: probeRows{has: true, active: sql.NullString{String: "gen-2", Valid: true}}, want: ScopeProbe{HasRows: true, ActiveGenerationID: "gen-2"}},
		{name: "no rows, own generation active", rows: probeRows{active: sql.NullString{String: "gen-2", Valid: true}}, want: ScopeProbe{ActiveGenerationID: "gen-2"}},
		{name: "rows, newer generation active", rows: probeRows{has: true, active: sql.NullString{String: "gen-3", Valid: true}}, want: ScopeProbe{HasRows: true, ActiveGenerationID: "gen-3", Superseded: true}},
		{name: "rows, null active generation", rows: probeRows{has: true}, want: ScopeProbe{HasRows: true}},
	}
	for _, tc := range cases {
		q := &scopeRowsQueryer{rows: &tc.rows}
		got, err := NewStore(q).ProbeScope(ctx, "  scope-a  ", " gen-2 ")
		if err != nil || got != tc.want {
			t.Fatalf("%s: ProbeScope() = %+v, %v; want %+v, nil", tc.name, got, err, tc.want)
		}
		if q.query != scopeProbeSQL || !reflect.DeepEqual(q.args, []any{"scope-a"}) {
			t.Fatalf("%s: query = %q args = %#v, want scopeProbeSQL [scope-a]", tc.name, q.query, q.args)
		}
	}

	boom := errors.New("connection reset")
	if _, err := NewStore(&scopeRowsQueryer{err: boom}).ProbeScope(ctx, "scope-a", "gen-2"); !errors.Is(err, boom) {
		t.Fatalf("ProbeScope() error = %v, want wrapped %v", err, boom)
	}
	if _, err := NewStore(&scopeRowsQueryer{rows: &probeRows{empty: true}}).ProbeScope(ctx, "scope-a", "gen-2"); err == nil {
		t.Fatal("ProbeScope() with no result row error = nil, want error")
	}
	for _, ids := range [][2]string{{"  ", "gen-2"}, {"scope-a", " "}} {
		blank := &scopeRowsQueryer{rows: &probeRows{has: true}}
		if _, err := NewStore(blank).ProbeScope(ctx, ids[0], ids[1]); err == nil || blank.query != "" {
			t.Fatalf("ProbeScope(%q, %q) error = %v query = %q, want error and no query", ids[0], ids[1], err, blank.query)
		}
	}
	var nilStore *Store
	if _, err := nilStore.ProbeScope(ctx, "scope-a", "gen-2"); err == nil {
		t.Fatal("nil Store ProbeScope() error = nil, want error")
	}
}
