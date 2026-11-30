// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestRecordingDBMarksItsSingleRowReads is the seeded pair for recordingDB's
// single-row flag. database/sql sends QueryRowContext to the driver as a
// QueryContext, so the connection reads the flag from its call stack: a
// QueryRowContext frame of database/sql's DB, Conn, Tx or Stmt. GREEN: each of
// the four single-row paths logs SingleRow, and an undecided one fails G2.
// RED: a QueryContext and an ExecContext of the same statement log no
// single-row read, so G2 stays quiet on them.
func TestRecordingDBMarksItsSingleRowReads(t *testing.T) {
	ctx := context.Background()
	const derived = "SELECT a FROM (SELECT a FROM ingestion_scopes) AS planted_derived"
	rec := &audit.Recorder{}
	database := recordingDB(rec)
	_ = database.QueryRowContext(ctx, derived).Scan(new(string))
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.QueryRowContext(ctx, derived).Scan(new(string))
	_ = conn.Close()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = tx.QueryRowContext(ctx, derived).Scan(new(string))
	_ = tx.Rollback()
	stmt, err := database.PrepareContext(ctx, derived)
	if err != nil {
		t.Fatal(err)
	}
	_ = stmt.QueryRowContext(ctx).Scan(new(string))
	rows, err := database.QueryContext(ctx, derived)
	if err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	if _, err := database.ExecContext(ctx, derived); err != nil {
		t.Fatal(err)
	}
	_ = stmt.Close()
	answers := rec.Answers()
	if len(answers) != 6 {
		t.Fatalf("recorded %d answers, want 6", len(answers))
	}
	for i, path := range []string{"DB", "Conn", "Tx", "Stmt"} {
		if !answers[i].SingleRow {
			t.Errorf("GREEN: the %s QueryRowContext read is not marked single-row", path)
		}
	}
	for i, path := range []string{"QueryContext", "ExecContext"} {
		if answers[4+i].SingleRow {
			t.Errorf("RED: the %s statement is marked single-row", path)
		}
	}
	if got := oneRowProblems([]answerSource{{"planted", answers[:4]}}, nil); len(got) != 1 {
		t.Errorf("GREEN: G2 reported %v on the single-row reads, want one problem", got)
	}
	if got := oneRowProblems([]answerSource{{"planted", answers[4:]}}, nil); len(got) != 0 {
		t.Errorf("RED: G2 reported %v on the QueryContext and ExecContext statements, want none", got)
	}
}
