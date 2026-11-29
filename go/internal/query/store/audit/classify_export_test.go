// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

// ClassifyCensusFragment classifies one SQL literal as the census does: a
// fragment that may be partial and whose binds it cannot see.
func ClassifyCensusFragment(sql string) Used {
	used := Used{Stores: map[string]string{}}
	classifyOne(Statement{SQL: sql}, censusScope{census: true}, &used)
	return used
}
