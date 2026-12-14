// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

// These seams let the external live plan proof EXPLAIN the exact statements
// the store issues, derived from the shipped table definition rather than
// hand-copied SQL.

// UpsertSQLForTest returns the shipped fenced upsert statement.
func UpsertSQLForTest() string { return inventoryTable.UpsertSQL() }

// DeleteSQLForTest returns the shipped fenced tombstone delete statement.
func DeleteSQLForTest() string { return inventoryTable.DeleteSQL() }

// ColumnCountForTest returns the upsert's parallel text[] argument count.
func ColumnCountForTest() int { return len(inventoryTable.Columns) }

// KeyWidthForTest returns the non-scope key column count of a deletion row.
func KeyWidthForTest() int { return inventoryTable.KeyWidth() }

// PruneSnapshotSQLForTest is the shipped complete-snapshot prune statement.
var PruneSnapshotSQLForTest = pruneSnapshotSQL

// EntryRowForTest renders one entry as the upsert's text cells.
func EntryRowForTest(write Write, e Entry) ([]string, error) { return entryRow(write, e) }
