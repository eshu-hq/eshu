// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	existsSQL    = `SELECT EXISTS (SELECT 1 FROM content_file_references WHERE repo_id = $1)`
	countSQL     = `SELECT count(*), sum(n), max(at) FROM fact_records WHERE fact_kind = $1`
	lookupSQL    = `SELECT name FROM ingestion_scopes WHERE scope_id = $1`
	setConfigSQL = `SELECT set_config('statement_timeout', $1, true)`
)

// TestRecorderAnswersAsAnEmptyDatabase is the seeded pair for the class
// answers. GREEN: a single-row EXISTS, count and set_config answer one row the
// way an empty PostgreSQL does, and a lookup answers sql.ErrNoRows. RED: with
// the default answer off every one of them answers sql.ErrNoRows, which no
// production database returns for the first three.
func TestRecorderAnswersAsAnEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	rec := &audit.Recorder{}
	var exists bool
	if err := rec.QueryRowContext(ctx, existsSQL, "r").Scan(&exists); err != nil || exists {
		t.Fatalf("GREEN: EXISTS scanned %v, %v; want false, nil", exists, err)
	}
	var count int64
	var sum sql.NullInt64
	var latest time.Time
	if err := rec.QueryRowContext(ctx, countSQL, "k").Scan(&count, &sum, &latest); err != nil ||
		count != 0 || sum.Valid || !latest.IsZero() {
		t.Fatalf("GREEN: count scanned %d, %v, %v, %v; want zero values and nil", count, sum, latest, err)
	}
	var applied string
	if err := rec.QueryRowContext(ctx, setConfigSQL, "250ms").Scan(&applied); err != nil || applied != "250ms" {
		t.Fatalf("GREEN: set_config scanned %q, %v; want the bind value", applied, err)
	}
	var literal string
	if err := rec.QueryRowContext(ctx, `SELECT set_config('jit', 'off', true)`).Scan(&literal); err != nil || literal != "off" {
		t.Fatalf("GREEN: set_config scanned %q, %v; want the literal value", literal, err)
	}
	var name string
	if err := rec.QueryRowContext(ctx, lookupSQL, "s").Scan(&name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GREEN: a lookup answered %v; want sql.ErrNoRows", err)
	}
	rows, err := rec.QueryContext(ctx, existsSQL, "r")
	if err != nil || !rows.Next() || rows.Scan(&exists) != nil || rows.Next() {
		t.Fatalf("GREEN: QueryContext of an EXISTS did not answer exactly one row: %v", err)
	}
	rows, _ = rec.QueryContext(ctx, lookupSQL, "s")
	if rows.Next() {
		t.Fatal("GREEN: QueryContext of a lookup answered a row")
	}
	if got := len(rec.Statements()); got != 7 {
		t.Fatalf("recorded %d statements, want 7", got)
	}
	if got := rec.DefaultFalse(); got != 2 {
		t.Fatalf("DefaultFalse = %d, want 2 (both EXISTS scans)", got)
	}

	bare := &audit.Recorder{NoDefault: true}
	for _, statement := range []string{existsSQL, countSQL, setConfigSQL} {
		if err := bare.QueryRowContext(ctx, statement, "x").Scan(new(any)); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("RED: with the default off %q answered %v; want sql.ErrNoRows", statement, err)
		}
	}
	if rows, _ := bare.QueryContext(ctx, existsSQL, "r"); rows.Next() {
		t.Error("RED: with the default off QueryContext answered a row")
	}
}

// TestRecorderFoundAnswersTrue is the seeded pair for the Found state: a
// default-answered EXISTS scans true, also into sql.NullBool, and counts no
// default-false answer; a count still scans zero.
func TestRecorderFoundAnswersTrue(t *testing.T) {
	ctx := context.Background()
	rec := &audit.Recorder{Found: true}
	var exists bool
	var nullable sql.NullBool
	if err := rec.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM t), EXISTS (SELECT 1 FROM u)`).
		Scan(&exists, &nullable); err != nil || !exists || !nullable.Valid || !nullable.Bool {
		t.Fatalf("GREEN: Found scanned %v, %v, %v; want true, true", exists, nullable, err)
	}
	var some bool
	if err := rec.QueryRowContext(ctx, `SELECT bool_or(x) FROM t`).Scan(&some); err != nil || some {
		t.Fatalf("GREEN: Found changed an aggregate: %v, %v", some, err)
	}
	if got := rec.DefaultFalse(); got != 0 {
		t.Fatalf("Found counted %d default-false answers, want 0", got)
	}
}

// TestRecorderRowsHookAnswersBothAPIs pins that the Rows hook answers a
// single-row read first, and that a hook answering a one-row statement with no
// row is logged empty for the one-row guard.
func TestRecorderRowsHookAnswersBothAPIs(t *testing.T) {
	ctx := context.Background()
	rec := &audit.Recorder{Rows: func(query string) db.Rows {
		switch query {
		case lookupSQL:
			return audit.StaticRows([]any{"found"})
		case existsSQL:
			return audit.StaticRows()
		}
		return nil
	}}
	var name string
	if err := rec.QueryRowContext(ctx, lookupSQL, "s").Scan(&name); err != nil || name != "found" {
		t.Fatalf("the hook did not answer QueryRowContext: %q, %v", name, err)
	}
	if err := rec.QueryRowContext(ctx, existsSQL, "r").Scan(new(bool)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an empty hook cursor answered %v; want sql.ErrNoRows", err)
	}
	rows, _ := rec.QueryContext(ctx, existsSQL, "r")
	if rows.Next() {
		t.Fatal("an empty hook cursor answered a row through QueryContext")
	}
	answers := rec.Answers()
	if len(answers) != 3 {
		t.Fatalf("logged %d answers, want 3", len(answers))
	}
	want := []audit.Answer{
		{SQL: lookupSQL, Class: audit.ClassRows, SingleRow: true, Hook: true},
		{SQL: existsSQL, Class: audit.ClassNoFrom, SingleRow: true, Hook: true, Empty: true},
		{SQL: existsSQL, Class: audit.ClassNoFrom, Hook: true, Empty: true},
	}
	for i := range want {
		if answers[i] != want[i] {
			t.Errorf("answer %d = %+v, want %+v", i, answers[i], want[i])
		}
	}
	rec.Reset()
	if len(rec.Answers()) != 0 || rec.DefaultFalse() != 0 {
		t.Fatal("Reset kept answers")
	}
}
