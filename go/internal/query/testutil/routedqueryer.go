// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

// RoutedQueryAnswer is one canned answer for OpenRoutedQueryTestDB. A query
// takes the first answer whose QueryContains is a substring of its SQL text
// and whose FirstArg equals its first bind value; an empty field matches any
// query. Answers are not consumed, so a route answers every query it matches.
//
// FirstArg exists because several read models share one SQL shape and bind
// their fact kind as $1 (the service-catalog and CI/CD run correlation
// stores): the text alone cannot tell them apart.
type RoutedQueryAnswer struct {
	// QueryContains routes by SQL text fragment.
	QueryContains string
	// FirstArg routes by the first bind value, compared as a string.
	FirstArg string
	// Columns are the column names the answer reports.
	Columns []string
	// Rows are the driver values the answer yields, one slice per row.
	Rows [][]driver.Value
	// Err, when non-nil, fails the matched query instead of returning rows.
	Err error
	// Admit, when non-nil, decides from the bound values whether the matched
	// query sees Rows or an empty result. It stands in for a SQL predicate the
	// fake does not evaluate, such as a repository-grant array.
	Admit func(args []driver.Value) bool
	// FilterRow, when non-nil and Admit passes, filters Rows row-by-row using
	// the bound query arguments (standing in for per-row SQL predicates such
	// as fact.scope_id = $4).
	FilterRow func(args, row []driver.Value) bool
}

var routedQueryerDriverSeq uint64

// OpenRoutedQueryTestDB opens a *sql.DB backed by a fake driver that routes
// each query to the first matching answer and records every query/args pair.
// A query no answer matches returns an empty result set, which is what a
// store reading an absent fact family sees. It exists for wiring tests that
// must build a handler through its production constructor (a *sql.DB, or a
// read store over one) and still drive several read models in one request.
// The DB closes when the test ends.
func OpenRoutedQueryTestDB(t *testing.T, answers []RoutedQueryAnswer) (*sql.DB, *ScopeQueryerRecorder) {
	t.Helper()

	name := fmt.Sprintf("routed-queryer-test-%d", atomic.AddUint64(&routedQueryerDriverSeq, 1))
	recorder := &ScopeQueryerRecorder{}
	sql.Register(name, &routedQueryerDriver{recorder: recorder, answers: answers})

	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, recorder
}

type routedQueryerDriver struct {
	recorder *ScopeQueryerRecorder
	answers  []RoutedQueryAnswer
}

func (d *routedQueryerDriver) Open(string) (driver.Conn, error) {
	return &routedQueryerConn{recorder: d.recorder, answers: d.answers}, nil
}

type routedQueryerConn struct {
	recorder *ScopeQueryerRecorder
	answers  []RoutedQueryAnswer
}

func (c *routedQueryerConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("Prepare not implemented")
}

func (c *routedQueryerConn) Close() error { return nil }

func (c *routedQueryerConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("Begin not implemented")
}

func (c *routedQueryerConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.recorder.record(query, args)
	for _, answer := range c.answers {
		if !routedAnswerMatches(answer, query, args) {
			continue
		}
		if answer.Err != nil {
			return nil, answer.Err
		}
		values := namedValues(args)
		if answer.Admit != nil && !answer.Admit(values) {
			return &scopeQueryerRows{columns: answer.Columns}, nil
		}
		rows := append([][]driver.Value(nil), answer.Rows...)
		if answer.FilterRow != nil {
			filtered := make([][]driver.Value, 0, len(rows))
			for _, row := range rows {
				if answer.FilterRow(values, row) {
					filtered = append(filtered, row)
				}
			}
			rows = filtered
		}
		return &scopeQueryerRows{columns: answer.Columns, rows: rows}, nil
	}
	return &scopeQueryerRows{}, nil
}

func routedAnswerMatches(answer RoutedQueryAnswer, query string, args []driver.NamedValue) bool {
	if answer.QueryContains != "" && !strings.Contains(query, answer.QueryContains) {
		return false
	}
	if answer.FirstArg == "" {
		return true
	}
	if len(args) == 0 {
		return false
	}
	first, ok := args[0].Value.(string)
	return ok && first == answer.FirstArg
}

func namedValues(args []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, 0, len(args))
	for _, arg := range args {
		out = append(out, arg.Value)
	}
	return out
}

// GrantArrayContains decodes a bound Postgres text-array value (the
// array.Of encoding, for example {"repo-a","repo-b"}) and reports whether it
// holds id, plus whether the array is unset or empty. An unset or empty grant
// array means an unscoped read in the stores that bind one.
func GrantArrayContains(arg driver.Value, id string) (contains bool, empty bool) {
	raw, _ := arg.(string)
	raw = strings.TrimSuffix(strings.TrimPrefix(raw, "{"), "}")
	if raw == "" {
		return false, true
	}
	for _, item := range strings.Split(raw, ",") {
		if strings.Trim(item, `"`) == id {
			return true, false
		}
	}
	return false, false
}
