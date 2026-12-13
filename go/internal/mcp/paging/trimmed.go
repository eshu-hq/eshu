// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package paging

import "github.com/eshu-hq/eshu/go/internal/query/pagination"

// Trimmed re-mints the canonical pagination block of a tool response that
// the MCP response budget cut to its first keep rows. Rows were dropped, so
// the block reports has_more with a lower-bound total, and next_args is next:
// the continuation that resumes at the first dropped row, or nil when the
// caller withholds it. A cursor-mode prior keeps cursor mode; any other prior
// map is treated as offset mode at offset. A prior that is not a decoded
// pagination object is returned unchanged.
func Trimmed(prior any, keep, offset int, next map[string]any) any {
	block, ok := prior.(map[string]any)
	if !ok {
		return prior
	}
	limit := wireInt(block["limit"])
	if block["mode"] == string(pagination.ModeCursor) {
		hasCursor := wireInt(block["current_page"]) == 0
		return pagination.CursorLowerBound(keep, limit, hasCursor, true, next, "")
	}
	meta := pagination.OffsetLowerBound(keep, limit, offset, true, "")
	meta.NextArgs = next
	return meta
}

func wireInt(value any) int {
	switch number := value.(type) {
	case float64:
		return int(number)
	case int:
		return number
	default:
		return 0
	}
}
