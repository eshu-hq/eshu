// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestRecordingDBRecordsEveryStatementPath pins that every way database/sql
// sends a statement lands on the Recorder with its bind arguments: a query, a
// single-row query, an exec, a prepared statement and a statement inside a
// transaction. A path that bypassed the Recorder would hide a *sql.DB port's
// read from the audit.
func TestRecordingDBRecordsEveryStatementPath(t *testing.T) {
	ctx := context.Background()
	rec := &audit.Recorder{}
	database := recordingDB(rec)

	rows, err := database.QueryContext(ctx, "SELECT 1 FROM a WHERE id = $1", "q")
	if err != nil {
		t.Fatalf("QueryContext: %v", err)
	}
	if rows.Next() {
		t.Fatal("QueryContext: want an empty cursor")
	}
	_ = rows.Close()
	var ignored string
	if err := database.QueryRowContext(ctx, "SELECT 1 FROM b WHERE id = $1", "r").Scan(&ignored); err == nil {
		t.Fatal("QueryRowContext: want sql.ErrNoRows from an empty answer")
	}
	if _, err := database.ExecContext(ctx, "UPDATE c SET x = $1", "e"); err != nil {
		t.Fatalf("ExecContext: %v", err)
	}
	stmt, err := database.PrepareContext(ctx, "SELECT 1 FROM d WHERE id = $1")
	if err != nil {
		t.Fatalf("PrepareContext: %v", err)
	}
	if _, err := stmt.QueryContext(ctx, "p"); err != nil {
		t.Fatalf("prepared QueryContext: %v", err)
	}
	_ = stmt.Close()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.QueryContext(ctx, "SELECT 1 FROM e WHERE id = $1", []string{"t"}); err != nil {
		t.Fatalf("tx QueryContext: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	want := []string{
		"SELECT 1 FROM a WHERE id = $1", "SELECT 1 FROM b WHERE id = $1", "UPDATE c SET x = $1",
		"SELECT 1 FROM d WHERE id = $1", "SELECT 1 FROM e WHERE id = $1",
	}
	got := rec.Statements()
	if len(got) != len(want) {
		t.Fatalf("recorded %d statements, want %d: %v", len(got), len(want), got)
	}
	for i, statement := range got {
		if statement.SQL != want[i] {
			t.Errorf("statement %d = %q, want %q", i, statement.SQL, want[i])
		}
		if len(statement.Args) != 1 {
			t.Errorf("statement %d carries %d args, want 1", i, len(statement.Args))
		}
	}
	if args, ok := got[4].Args[0].([]string); !ok || !slices.Equal(args, []string{"t"}) {
		t.Errorf("a []string bind should reach the Recorder unconverted: got %#v", got[4].Args[0])
	}
}

// TestRecordingDBStatementsAreClassified is the seeded RED/GREEN pair for the
// recording *sql.DB. A production store whose constructor takes a *sql.DB (the
// governance audit store behind StatusHandler.GovernanceAudit, built the way
// serve_router.go builds it) reads governance_audit_events, and a fact read
// whose kind is a bind argument resolves through the driver. RED: a
// declaration that omits each store fails. GREEN: one that names it passes.
// The manifest dependency store (ManifestDependencies) records its reads too.
func TestRecordingDBStatementsAreClassified(t *testing.T) {
	ctx := context.Background()

	governance := &audit.Recorder{}
	if _, err := query.CoreGovernanceAuditStore(recordingDB(governance), nil, nil).Summary(ctx); err != nil {
		t.Logf("governance audit Summary over an empty answer: %v", err)
	}
	assertSeededStore(t, "governance audit summary", governance, "read_table:governance_audit_events")

	facts := &audit.Recorder{}
	rows, err := recordingDB(facts).QueryContext(ctx,
		"SELECT payload FROM fact_records WHERE fact_kind = $1", "reducer_supply_chain_impact_finding")
	if err != nil {
		t.Fatalf("fact read: %v", err)
	}
	_ = rows.Close()
	assertSeededStore(t, "bind-kind fact read", facts, audit.StoreFactRecordsReducer)

	manifestReads := &audit.Recorder{}
	store := manifest.NewPostgresManifestDependencyStore(recordingDB(manifestReads), nil, nil)
	_, _, _ = store.ListRepositoryManifestDependencyFacts(ctx, "scope:r", nil, "", 10, false)
	if len(manifestReads.Statements()) == 0 {
		t.Error("the manifest dependency store over the recording *sql.DB recorded no statement")
	}
}

// assertSeededStore runs the RED/GREEN pair for one recorded read: it must
// classify to want alone, fail a declaration without want, and pass one with it.
func assertSeededStore(t *testing.T, name string, rec *audit.Recorder, want string) {
	t.Helper()
	if len(rec.Statements()) == 0 {
		t.Fatalf("%s: nothing recorded", name)
	}
	used := audit.Classify(rec.Statements()...)
	if len(used.Unresolved) != 0 {
		t.Errorf("%s: unresolved reads %v", name, used.Unresolved)
	}
	if _, ok := used.Stores[want]; !ok || len(used.Stores) != 1 {
		t.Errorf("%s: classified %v, want only %s", name, used.Stores, want)
	}
	if violations := audit.Undeclared([]string{audit.StoreGraph}, used); len(violations) == 0 {
		t.Errorf("RED: %s passes a declaration that omits %s", name, want)
	}
	if violations := audit.Undeclared([]string{want}, used); len(violations) != 0 {
		t.Errorf("GREEN: %s fails a declaration that names %s: %v", name, want, violations)
	}
}

// TestRecordingDBRefusesRowsItCannotReplay pins the loud failure for a
// Recorder.Rows hook that answers a recordingDB statement with a row: the row
// cannot reach database/sql (a db.Rows cursor carries no column list), so the
// statement panics rather than answer empty and hide the branch the row would
// drive. A hook that answers nil leaves the statement recorded and empty.
func TestRecordingDBRefusesRowsItCannotReplay(t *testing.T) {
	ctx := context.Background()
	rec := &audit.Recorder{Rows: func(sql string) db.Rows {
		if strings.Contains(sql, "FROM answered") {
			return audit.StaticRows([]any{"x"})
		}
		return nil
	}}
	database := recordingDB(rec)
	rows, err := database.QueryContext(ctx, "SELECT 1 FROM quiet")
	if err != nil {
		t.Fatalf("a nil hook answer: %v", err)
	}
	_ = rows.Close()
	func() {
		defer func() {
			if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "Recorder.Rows") {
				t.Errorf("RED: a hook row through recordingDB did not fail loudly: %v", r)
			}
		}()
		_, _ = database.QueryContext(ctx, "SELECT 1 FROM answered")
	}()
	if got := len(rec.Statements()); got != 2 {
		t.Errorf("recorded %d statements, want 2 (the refused one is still recorded)", got)
	}
}
