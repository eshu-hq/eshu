// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

// These seams let the external live plan proof EXPLAIN the exact statements
// Store.Replace issues, derived from the shipped table definition and prune
// constant rather than hand-copied SQL.

// UpsertSQLForTest returns the shipped fenced upsert statement.
func UpsertSQLForTest() string { return bindingsTable.UpsertSQL() }

// DeleteSQLForTest returns the shipped fenced tombstone delete statement.
func DeleteSQLForTest() string { return bindingsTable.DeleteSQL() }

// ColumnCountForTest returns the upsert's parallel text[] argument count.
func ColumnCountForTest() int { return len(bindingsTable.Columns) }

// KeyWidthForTest returns the non-scope key column count of a deletion row.
func KeyWidthForTest() int { return bindingsTable.KeyWidth() }

// PruneSnapshotSQLForTest is the shipped complete-snapshot prune statement.
var PruneSnapshotSQLForTest = pruneSnapshotSQL

// BindingRowForTest renders one binding as the upsert's text cells.
func BindingRowForTest(write Write, b Binding) ([]string, error) { return bindingRow(write, b) }
