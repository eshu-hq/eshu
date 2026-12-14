// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

// These seams let the external live plan proof EXPLAIN the exact statements
// the store issues, derived from the shipped table definition rather than
// hand-copied SQL.

// UpsertSQLForTest returns the shipped fenced upsert statement.
func UpsertSQLForTest() string { return workItemsTable.UpsertSQL() }

// DeleteSQLForTest returns the shipped fenced tombstone delete statement.
func DeleteSQLForTest() string { return workItemsTable.DeleteSQL() }

// ColumnCountForTest returns the upsert's parallel text[] argument count.
func ColumnCountForTest() int { return len(workItemsTable.Columns) }

// KeyWidthForTest returns the non-scope key column count of a deletion row.
func KeyWidthForTest() int { return workItemsTable.KeyWidth() }

// ItemRowForTest renders one work item as the upsert's text cells.
func ItemRowForTest(write Write, item WorkItem) ([]string, error) { return itemRow(write, item) }
