// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

// zeroRowsResult is a sql.Result that reports no affected rows, so CAS
// stores under test see the stale-fence outcome.
type zeroRowsResult struct{}

// LastInsertId always returns 0.
func (zeroRowsResult) LastInsertId() (int64, error) { return 0, nil }

// RowsAffected always returns 0.
func (zeroRowsResult) RowsAffected() (int64, error) { return 0, nil }
