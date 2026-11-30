// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Recorder is a db.ReadStore that captures every statement a store issues and
// answers each as an empty PostgreSQL database would, so a probe can drive a
// production store through a branch and read back the exact SQL and bind
// arguments it chose, with no database. The captured text comes from the same
// package variables and builders the store uses in production, which is why a
// recorder sees what a source scan of the query text cannot: strings assembled
// at init, and fact kinds that arrive only as bind arguments.
//
// The answer follows the statement's OneRowClass (one_row.go): a statement an
// empty database answers with one row (an EXISTS, a set_config, an ungrouped
// count) gets that row of zero values, or the set_config value, through both
// QueryContext and QueryRowContext; every other statement answers empty, and a
// single-row read of it answers sql.ErrNoRows. A store that stopped at its
// first single-row read before this answer reaches the statements behind it.
//
// Rows, when set, answers a statement first, through both APIs: a single-row
// read takes the first row of the hook's cursor. A probe seeds a row where an
// empty database would return a non-zero value, or where it walks a
// multi-step handler past a lookup.
type Recorder struct {
	// Rows optionally returns the cursor for one statement.
	Rows func(sql string) db.Rows
	// Found makes every bool a default-answered noFrom statement scans true:
	// the state in which each EXISTS finds its row. A probe that recorded a
	// default-false answer (DefaultFalse) runs again with Found set, and the
	// two runs are read as one.
	Found bool
	// NoDefault turns the class answer off: every statement Rows does not
	// answer gets an empty result. It is the RED half of the seeded pairs that
	// prove a probe needs the one-row answer.
	NoDefault bool

	mu           sync.Mutex
	statements   []Statement
	answers      []Answer
	defaultFalse int
}

// Answer is how the Recorder answered one recorded statement, in statement
// order. The one-row guards read it: a one-row class answered with no row,
// and an undecided single-row read, are failures a probe must fix or pin.
type Answer struct {
	// SQL is the statement text.
	SQL string
	// Class is the statement's OneRowClass.
	Class OneRowClass
	// SingleRow reports a statement sent through QueryRowContext.
	SingleRow bool
	// Hook reports a statement the Rows hook (or a recordingDB seed) answered.
	Hook bool
	// Empty reports an answer with no row.
	Empty bool
}

var (
	_ db.ReadStore       = (*Recorder)(nil)
	_ db.ReadTransaction = (*snapshot)(nil)
)

// Statements returns a copy of the statements captured so far, in order.
func (r *Recorder) Statements() []Statement {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Statement(nil), r.statements...)
}

// Answers returns a copy of the answers given so far, one per statement, in
// order.
func (r *Recorder) Answers() []Answer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Answer(nil), r.answers...)
}

// DefaultFalse returns how many default-answered noFrom rows scanned false
// into a bool: the reads the Found state would answer true.
func (r *Recorder) DefaultFalse() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.defaultFalse
}

// Reset drops the captured statements and answers.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statements, r.answers, r.defaultFalse = nil, nil, 0
}

func (r *Recorder) record(query string, args []any, answer Answer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statements = append(r.statements, Statement{SQL: query, Args: append([]any(nil), args...)})
	r.answers = append(r.answers, answer)
}

func (r *Recorder) countFalse(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defaultFalse += n
}

func (r *Recorder) hook(query string) db.Rows {
	if r.Rows == nil {
		return nil
	}
	return r.Rows(query)
}

// QueryContext records the statement and answers it: from Rows, else one
// class row for a one-row class, else an empty cursor.
func (r *Recorder) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	plan := oneRowPlanOf(query)
	answer := Answer{SQL: query, Class: plan.class}
	if rows := r.hook(query); rows != nil {
		answer.Hook = true
		if plan.class.OneRow() {
			peeked := &peekedRows{Rows: rows}
			peeked.first = rows.Next()
			answer.Empty, rows = !peeked.first, peeked
		}
		r.record(query, args, answer)
		return rows, nil
	}
	if r.NoDefault || !plan.class.OneRow() {
		answer.Empty = true
		r.record(query, args, answer)
		return emptyRows{}, nil
	}
	r.record(query, args, answer)
	return &classRows{row: r.classRow(plan, args)}, nil
}

// QueryRowContext records the statement and answers it: the first row of the
// Rows cursor, else one class row for a one-row class, else sql.ErrNoRows.
func (r *Recorder) QueryRowContext(_ context.Context, query string, args ...any) db.Row {
	plan := oneRowPlanOf(query)
	answer := Answer{SQL: query, Class: plan.class, SingleRow: true}
	if rows := r.hook(query); rows != nil {
		answer.Hook = true
		if !rows.Next() {
			answer.Empty = true
			r.record(query, args, answer)
			return emptyRow{}
		}
		r.record(query, args, answer)
		return rows
	}
	if r.NoDefault || !plan.class.OneRow() {
		answer.Empty = true
		r.record(query, args, answer)
		return emptyRow{}
	}
	r.record(query, args, answer)
	return r.classRow(plan, args)
}

// RecordAnswered records a statement its caller answers itself, as the
// recording *sql.DB does for a port database/sql reads: it applies no class
// answer, because a db.Rows cursor carries no column list for database/sql.
// answered reports whether the caller answers with at least one row or reads
// no result (an exec). singleRow reports a single-row read, which the caller
// must establish itself: database/sql sends QueryRowContext to its driver as
// a QueryContext. It returns the Rows hook's cursor, nil when there is none,
// so the caller can refuse a hook row it cannot deliver.
func (r *Recorder) RecordAnswered(query string, args []any, answered, singleRow bool) db.Rows {
	rows := r.hook(query)
	r.record(query, args, Answer{
		SQL: query, Class: oneRowPlanOf(query).class, SingleRow: singleRow,
		Hook: rows != nil || answered, Empty: rows == nil && !answered,
	})
	return rows
}

// BeginReadOnlySnapshot returns a transaction whose reads record through r.
func (r *Recorder) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return &snapshot{recorder: r}, nil
}

type snapshot struct{ recorder *Recorder }

func (s *snapshot) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return s.recorder.QueryContext(ctx, query, args...)
}

func (s *snapshot) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return s.recorder.QueryRowContext(ctx, query, args...)
}

func (*snapshot) Commit() error   { return nil }
func (*snapshot) Rollback() error { return nil }

type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return errors.New("audit: empty cursor") }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

type emptyRow struct{}

func (emptyRow) Scan(...any) error { return sql.ErrNoRows }

// classRow is the one row an empty database returns for a one-row class.
type classRow struct {
	recorder *Recorder
	plan     oneRowPlan
	value    any
	found    bool
}

func (r *Recorder) classRow(plan oneRowPlan, args []any) *classRow {
	return &classRow{recorder: r, plan: plan, value: plan.value(args), found: r.Found}
}

// Scan assigns the set_config value to its one destination, or else sets every
// destination to its zero value (a sql.Scanner scans nil). A noFrom bool scans
// false, or true in the Found state; each false is counted for DefaultFalse.
func (c *classRow) Scan(dest ...any) error {
	if c.plan.class == ClassSetConfig {
		if len(dest) != 1 {
			return fmt.Errorf("audit: scan %d destinations from a set_config row", len(dest))
		}
		return assignValue(dest[0], c.value)
	}
	truth := c.found && c.plan.class == ClassNoFrom
	falses := 0
	for i, d := range dest {
		switch target := d.(type) {
		case *bool:
			*target = truth
		case *sql.NullBool:
			*target = sql.NullBool{Bool: truth, Valid: truth}
		case sql.Scanner:
			if err := target.Scan(nil); err != nil {
				return fmt.Errorf("audit: destination %d: %w", i, err)
			}
			continue
		default:
			value := reflect.ValueOf(d)
			if value.Kind() != reflect.Pointer || value.IsNil() {
				return fmt.Errorf("audit: destination %d is not a pointer", i)
			}
			value.Elem().SetZero()
			continue
		}
		if !truth && c.plan.class == ClassNoFrom {
			falses++
		}
	}
	if falses > 0 && !c.found {
		c.recorder.countFalse(falses)
	}
	return nil
}

// assignValue scans value into dest: a sql.Scanner scans it, a destination of
// the value's type takes it, and a string destination takes its text.
func assignValue(dest, value any) error {
	if scanner, ok := dest.(sql.Scanner); ok {
		return scanner.Scan(value)
	}
	target := reflect.ValueOf(dest)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return errors.New("audit: set_config destination is not a pointer")
	}
	switch source := reflect.ValueOf(value); {
	case value == nil:
		target.Elem().SetZero()
	case source.Type().AssignableTo(target.Elem().Type()):
		target.Elem().Set(source)
	case target.Elem().Kind() == reflect.String:
		target.Elem().SetString(fmt.Sprint(value))
	default:
		return fmt.Errorf("audit: cannot assign %T to %s", value, target.Elem().Type())
	}
	return nil
}

// classRows is a cursor over one classRow.
type classRows struct {
	row  *classRow
	done bool
}

func (c *classRows) Next() bool {
	if c.done {
		return false
	}
	c.done = true
	return true
}

func (c *classRows) Scan(dest ...any) error { return c.row.Scan(dest...) }
func (*classRows) Err() error               { return nil }
func (*classRows) Close() error             { return nil }

// peekedRows is a hook cursor whose first Next ran at record time, so the
// Recorder can log whether a one-row statement got a row.
type peekedRows struct {
	db.Rows
	first, started bool
}

func (p *peekedRows) Next() bool {
	if !p.started {
		p.started = true
		return p.first
	}
	return p.Rows.Next()
}

// StaticRows returns a cursor over fixed rows, so a probe can answer a
// watermark or existence read and let a multi-step store reach its next
// statement. Scan assigns each value to the matching destination pointer, which
// must have the value's exact type.
func StaticRows(rows ...[]any) db.Rows { return &staticRows{rows: rows, index: -1} }

type staticRows struct {
	rows  [][]any
	index int
}

func (s *staticRows) Next() bool { s.index++; return s.index < len(s.rows) }

func (s *staticRows) Scan(dest ...any) error {
	row := s.rows[s.index]
	if len(dest) != len(row) {
		return fmt.Errorf("audit: scan %d destinations from %d values", len(dest), len(row))
	}
	for i, value := range row {
		target := reflect.ValueOf(dest[i])
		if target.Kind() != reflect.Pointer || target.IsNil() {
			return fmt.Errorf("audit: destination %d is not a pointer", i)
		}
		source := reflect.ValueOf(value)
		if !source.Type().AssignableTo(target.Elem().Type()) {
			return fmt.Errorf("audit: cannot assign %s to %s", source.Type(), target.Elem().Type())
		}
		target.Elem().Set(source)
	}
	return nil
}

func (*staticRows) Err() error   { return nil }
func (*staticRows) Close() error { return nil }
