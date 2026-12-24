// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rank

// BlockKey is the response data key that carries a walk page's state.
const BlockKey = "rank_walk"

// RowIDKey is the row field a walk keys rows by on both routes.
const RowIDKey = "entity_id"

// Block returns the response rank_walk block for the page. next_cursor is
// absent at the window end. ranked is true only for OrderHybrid.
func (p Page) Block() map[string]any {
	block := map[string]any{
		"lane":              p.Lane,
		"order":             p.Order,
		"ranked":            p.Order == OrderHybrid,
		"page_cursor":       p.PageCursor,
		"position":          p.Position,
		"window_rows":       p.WindowRows,
		"window_size":       WindowSize,
		"window_end":        p.WindowEnd,
		"lexical_truncated": p.LexicalTruncated,
		"excluded_rows":     p.Excluded,
	}
	if p.NextCursor != "" {
		block["next_cursor"] = p.NextCursor
	}
	return block
}
