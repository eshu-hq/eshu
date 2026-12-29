// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// affectedResult is a sql.Result whose RowsAffected is configurable, unlike
// the shared zero-valued result helper. Shared across fake-DB test doubles in this package.
type affectedResult struct {
	affected int64
}

func (r affectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r affectedResult) RowsAffected() (int64, error) { return r.affected, nil }
