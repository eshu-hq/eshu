// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

// RowsAffected returns the deleted/written row count of an Exec result,
// treating an uncountable result as zero rather than failing the Write: the
// count feeds the #6837 trigger signal only, never correctness.
func RowsAffected(res interface{ RowsAffected() (int64, error) }) int64 {
	if res == nil {
		return 0
	}
	n, err := res.RowsAffected()
	if err != nil || n < 0 {
		return 0
	}
	return n
}
