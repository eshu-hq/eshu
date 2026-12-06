// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"context"
	"database/sql/driver"
	"testing"
)

func TestOpenRoutedQueryTestDBFilterRowEvaluatesPerRow(t *testing.T) {
	t.Parallel()

	db, _ := OpenRoutedQueryTestDB(t, []RoutedQueryAnswer{
		{
			QueryContains: "SELECT id FROM items",
			Columns:       []string{"id", "scope_id"},
			Rows: [][]driver.Value{
				{"row-a", "scope-a"},
				{"row-b", "scope-b"},
			},
			FilterRow: func(args, row []driver.Value) bool {
				return len(args) == 1 && args[0] == row[1]
			},
		},
	})

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM items WHERE scope_id = $1", "scope-b")
	if err != nil {
		t.Fatalf("QueryContext() error = %v", err)
	}
	defer func() { _ = rows.Close() }()

	var got []string
	for rows.Next() {
		var id, scope string
		if err := rows.Scan(&id, &scope); err != nil {
			t.Fatalf("Scan() error = %v", err)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err() = %v", err)
	}
	if len(got) != 1 || got[0] != "row-b" {
		t.Fatalf("filtered ids = %v, want [row-b]", got)
	}
}
