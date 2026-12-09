// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagination

import "maps"

// Mode identifies the pagination strategy used by a list endpoint.
type Mode string

const (
	// ModeOffset indicates zero-based offset/limit pagination.
	ModeOffset Mode = "offset"
	// ModeCursor indicates keyset cursor pagination.
	ModeCursor Mode = "cursor"
)

// TotalCountAccuracy describes how total_count was determined.
type TotalCountAccuracy string

const (
	// AccuracyExact indicates total_count equals the exact count of matching rows.
	AccuracyExact TotalCountAccuracy = "exact"
	// AccuracyLowerBound indicates total_count is a guaranteed lower bound
	// (the true total is >= total_count) because an exact count was not run.
	AccuracyLowerBound TotalCountAccuracy = "lower_bound"
	// AccuracyEstimate indicates total_count is an approximate estimate.
	AccuracyEstimate TotalCountAccuracy = "estimate"
)

// Metadata is the canonical pagination block emitted under "pagination" on
// list API responses.
type Metadata struct {
	Mode                Mode               `json:"mode"`
	Returned            int                `json:"returned"`
	Limit               int                `json:"limit"`
	TotalCount          int                `json:"total_count"`
	TotalCountAccuracy  TotalCountAccuracy `json:"total_count_accuracy"`
	TotalPages          int                `json:"total_pages"`
	CurrentPage         int                `json:"current_page"`
	HasMore             bool               `json:"has_more"`
	NextArgs            map[string]any     `json:"next_args,omitempty"`
	SuggestedRollupTool string             `json:"suggested_rollup_tool,omitempty"`
}

// OffsetExact builds canonical offset-mode pagination metadata when an exact
// matching total count was queried.
//
// If totalCount is inconsistent with the observed window (for example due to
// concurrent writes between a count query and a list read so that
// totalCount < offset+returned, or hasMore is true while
// totalCount <= offset+returned), totalCount is raised to the observed lower
// bound and total_count_accuracy is downgraded to AccuracyLowerBound rather
// than emitting a contradictory exact claim.
func OffsetExact(
	returned int,
	limit int,
	offset int,
	totalCount int,
	hasMore bool,
	suggestedRollupTool string,
) Metadata {
	returned = clampNonNegative(returned)
	limit = clampNonNegative(limit)
	offset = clampNonNegative(offset)
	totalCount = clampNonNegative(totalCount)

	accuracy := AccuracyExact
	minTotal := offset + returned
	if hasMore {
		minTotal = offset + returned + 1
	}
	if totalCount < minTotal {
		totalCount = minTotal
		accuracy = AccuracyLowerBound
	}

	var nextArgs map[string]any
	if hasMore {
		nextArgs = map[string]any{"offset": offset + returned}
	}

	return Metadata{
		Mode:                ModeOffset,
		Returned:            returned,
		Limit:               limit,
		TotalCount:          totalCount,
		TotalCountAccuracy:  accuracy,
		TotalPages:          calcTotalPages(totalCount, limit),
		CurrentPage:         calcOffsetCurrentPage(offset, limit),
		HasMore:             hasMore,
		NextArgs:            nextArgs,
		SuggestedRollupTool: suggestedRollupTool,
	}
}

// OffsetLowerBound builds canonical offset-mode pagination metadata when only
// bounded probing (limit + 1) was executed without a separate total-count read.
//
// When hasMore is true, total_count is set to offset + returned + 1 with
// AccuracyLowerBound so total_pages is at least current_page + 1 for full
// pages and never falsely reports page length as exact.
//
// When hasMore is false and either offset == 0 or returned > 0, the final
// matching item has been observed so total_count is offset + returned with
// AccuracyExact. When hasMore is false, offset > 0, and returned == 0, the
// request skipped past the end of the result set without observing its true
// cardinality, so total_count is 0 with AccuracyLowerBound.
func OffsetLowerBound(
	returned int,
	limit int,
	offset int,
	hasMore bool,
	suggestedRollupTool string,
) Metadata {
	returned = clampNonNegative(returned)
	limit = clampNonNegative(limit)
	offset = clampNonNegative(offset)

	var (
		totalCount int
		accuracy   TotalCountAccuracy
		nextArgs   map[string]any
	)
	switch {
	case hasMore:
		totalCount = offset + returned + 1
		accuracy = AccuracyLowerBound
		nextArgs = map[string]any{"offset": offset + returned}
	case offset == 0 || returned > 0:
		totalCount = offset + returned
		accuracy = AccuracyExact
	default:
		totalCount = 0
		accuracy = AccuracyLowerBound
	}

	return Metadata{
		Mode:                ModeOffset,
		Returned:            returned,
		Limit:               limit,
		TotalCount:          totalCount,
		TotalCountAccuracy:  accuracy,
		TotalPages:          calcTotalPages(totalCount, limit),
		CurrentPage:         calcOffsetCurrentPage(offset, limit),
		HasMore:             hasMore,
		NextArgs:            nextArgs,
		SuggestedRollupTool: suggestedRollupTool,
	}
}

// CursorExact builds canonical keyset-cursor pagination metadata when an exact
// matching total count was queried.
//
// When hasCursor is false, current_page is 1 (first page). When hasCursor is
// true, current_page is 0 because keyset cursors do not encode a page index.
// If totalCount falls below the observed lower bound, it is clamped upward and
// total_count_accuracy is downgraded to AccuracyLowerBound.
func CursorExact(
	returned int,
	limit int,
	totalCount int,
	hasCursor bool,
	hasMore bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) Metadata {
	returned = clampNonNegative(returned)
	limit = clampNonNegative(limit)
	totalCount = clampNonNegative(totalCount)

	accuracy := AccuracyExact
	minTotal := returned
	if hasMore {
		minTotal = returned + 1
	}
	if totalCount < minTotal {
		totalCount = minTotal
		accuracy = AccuracyLowerBound
	}

	return Metadata{
		Mode:                ModeCursor,
		Returned:            returned,
		Limit:               limit,
		TotalCount:          totalCount,
		TotalCountAccuracy:  accuracy,
		TotalPages:          calcTotalPages(totalCount, limit),
		CurrentPage:         calcCursorCurrentPage(hasCursor),
		HasMore:             hasMore,
		NextArgs:            cloneNextArgs(hasMore, nextArgs),
		SuggestedRollupTool: suggestedRollupTool,
	}
}

// CursorLowerBound builds canonical keyset-cursor pagination metadata when no
// separate total-count query was executed.
//
// When neither a cursor was supplied nor more rows exist (!hasCursor && !hasMore),
// the entire matching set fit on the first page so total_count equals returned
// with AccuracyExact. Otherwise total_count is a lower bound (returned + 1 when
// hasMore is true, or returned on a terminal post-cursor page) with
// AccuracyLowerBound.
func CursorLowerBound(
	returned int,
	limit int,
	hasCursor bool,
	hasMore bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) Metadata {
	returned = clampNonNegative(returned)
	limit = clampNonNegative(limit)

	var (
		totalCount int
		accuracy   TotalCountAccuracy
	)
	switch {
	case !hasCursor && !hasMore:
		totalCount = returned
		accuracy = AccuracyExact
	case hasMore:
		totalCount = returned + 1
		accuracy = AccuracyLowerBound
	default:
		totalCount = returned
		accuracy = AccuracyLowerBound
	}

	return Metadata{
		Mode:                ModeCursor,
		Returned:            returned,
		Limit:               limit,
		TotalCount:          totalCount,
		TotalCountAccuracy:  accuracy,
		TotalPages:          calcTotalPages(totalCount, limit),
		CurrentPage:         calcCursorCurrentPage(hasCursor),
		HasMore:             hasMore,
		NextArgs:            cloneNextArgs(hasMore, nextArgs),
		SuggestedRollupTool: suggestedRollupTool,
	}
}

func clampNonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func calcTotalPages(totalCount, limit int) int {
	if limit <= 0 || totalCount <= 0 {
		return 0
	}
	return (totalCount + limit - 1) / limit
}

func calcOffsetCurrentPage(offset, limit int) int {
	if limit <= 0 {
		return 0
	}
	return offset/limit + 1
}

func calcCursorCurrentPage(hasCursor bool) int {
	if hasCursor {
		return 0
	}
	return 1
}

func cloneNextArgs(hasMore bool, nextArgs map[string]any) map[string]any {
	if !hasMore || len(nextArgs) == 0 {
		return nil
	}
	return maps.Clone(nextArgs)
}
