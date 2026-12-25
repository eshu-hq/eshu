// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

// PaginationMetadata mirrors the canonical API pagination metadata envelope
// carried on paginated evidence-citation responses.
type PaginationMetadata struct {
	Mode                string         `json:"mode"`
	Returned            int            `json:"returned"`
	Limit               int            `json:"limit"`
	TotalCount          int            `json:"total_count"`
	TotalCountAccuracy  string         `json:"total_count_accuracy"`
	TotalPages          int            `json:"total_pages"`
	CurrentPage         int            `json:"current_page"`
	HasMore             bool           `json:"has_more"`
	NextArgs            map[string]any `json:"next_args,omitempty"`
	SuggestedRollupTool string         `json:"suggested_rollup_tool,omitempty"`
}
