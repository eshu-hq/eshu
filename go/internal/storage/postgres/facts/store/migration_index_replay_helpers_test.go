// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build integration

package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// migrationIndexReplayRecorder applies bootstrap definitions while reading the
// index state on one table either side of each statement, so a definition whose
// effect a later definition undoes is caught per statement.
type migrationIndexReplayRecorder struct {
	db      SQLDB
	t       *testing.T
	schema  string
	table   string
	changes []string
	events  []migrationIndexChange
}

type migrationIndexChange struct {
	Statement string
	Index     string
	Kind      string
}

func (recorder *migrationIndexReplayRecorder) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	before := migrationIndexStateLive(ctx, recorder.t, recorder.db.DB, recorder.schema, recorder.table)
	result, err := recorder.db.ExecContext(ctx, query, args...)
	after := migrationIndexStateLive(ctx, recorder.t, recorder.db.DB, recorder.schema, recorder.table)
	statement := migrationStatementSummaryLive(query)
	for name, relfilenode := range after {
		previous, ok := before[name]
		switch {
		case !ok:
			recorder.note(statement, name, "built",
				fmt.Sprintf("%q built index %s", statement, name))
		case previous != relfilenode:
			recorder.note(statement, name, "rebuilt",
				fmt.Sprintf("%q rebuilt index %s (relfilenode %d -> %d)",
					statement, name, previous, relfilenode))
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			recorder.note(statement, name, "dropped",
				fmt.Sprintf("%q dropped index %s", statement, name))
		}
	}
	return result, err
}

func (recorder *migrationIndexReplayRecorder) note(statement, index, kind, rendered string) {
	recorder.changes = append(recorder.changes, rendered)
	recorder.events = append(recorder.events, migrationIndexChange{
		Statement: statement,
		Index:     index,
		Kind:      kind,
	})
}

func migrationStatementSummaryLive(query string) string {
	for _, line := range strings.Split(query, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		return trimmed
	}
	return strings.TrimSpace(query)
}

func migrationIndexStateLive(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	schema string,
	table string,
) map[string]int64 {
	t.Helper()

	rows, err := db.QueryContext(ctx, `
SELECT index_class.relname, index_class.relfilenode
FROM pg_index AS index_entry
JOIN pg_class AS index_class ON index_class.oid = index_entry.indexrelid
JOIN pg_class AS table_class ON table_class.oid = index_entry.indrelid
JOIN pg_namespace AS namespace ON namespace.oid = table_class.relnamespace
WHERE namespace.nspname = $1
  AND table_class.relname = $2
`, schema, table)
	if err != nil {
		t.Fatalf("read %s index state: %v", table, err)
	}
	defer func() { _ = rows.Close() }()

	state := map[string]int64{}
	for rows.Next() {
		var name string
		var relfilenode int64
		if err := rows.Scan(&name, &relfilenode); err != nil {
			t.Fatalf("scan %s index state: %v", table, err)
		}
		state[name] = relfilenode
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s index state: %v", table, err)
	}
	return state
}

func migrationIndexNamesLive(state map[string]int64) []string {
	names := make([]string, 0, len(state))
	for name := range state {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func assertIndexValidAndReady(ctx context.Context, t *testing.T, db *sql.DB, schema, indexName string, wantPresent bool) {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT i.indisvalid, i.indisready
FROM pg_index AS i
JOIN pg_class AS c ON c.oid = i.indexrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2
`, schema, indexName)
	if err != nil {
		t.Fatalf("inspect index %s: %v", indexName, err)
	}
	defer func() { _ = rows.Close() }()

	present := false
	for rows.Next() {
		var valid, ready bool
		if err := rows.Scan(&valid, &ready); err != nil {
			t.Fatalf("scan index state %s: %v", indexName, err)
		}
		present = true
		if !valid || !ready {
			t.Errorf("index %s state valid=%t ready=%t, want true/true", indexName, valid, ready)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate index state %s: %v", indexName, err)
	}
	if present != wantPresent {
		t.Fatalf("index %s present=%t, want %t", indexName, present, wantPresent)
	}
}
