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

// WithMinTotalCount returns a copy of m whose TotalCount is at least minTotal
// and whose TotalPages is recomputed from the resulting TotalCount and Limit.
// When raising TotalCount above an AccuracyExact claim, TotalCountAccuracy is
// downgraded to AccuracyLowerBound.
func (m Metadata) WithMinTotalCount(minTotal int) Metadata {
	minTotal = clampNonNegative(minTotal)
	if minTotal <= m.TotalCount {
		return m
	}
	m.TotalCount = minTotal
	if m.TotalCountAccuracy == AccuracyExact {
		m.TotalCountAccuracy = AccuracyLowerBound
	}
	m.TotalPages = calcTotalPages(m.TotalCount, m.Limit)
	return m
}

// OffsetExact builds canonical offset-mode pagination metadata when an exact
// matching total count was queried.
//
// When returned > 0 and totalCount is inconsistent with the observed window
// (for example due to concurrent writes between a count query and a list read
// so that totalCount < offset+returned, or hasMore is true while
// totalCount <= offset+returned), totalCount is raised to the observed lower
// bound and total_count_accuracy is downgraded to AccuracyLowerBound rather
// than emitting a contradictory exact claim. When returned == 0, offset does
// not imply rows exist (past-end offsets and empty grants preserve the exact
// totalCount), and next_args is omitted so callers never receive a
// non-advancing continuation offset.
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
	minTotal := 0
	switch {
	case hasMore && returned > 0:
		minTotal = offset + returned + 1
	case returned > 0:
		minTotal = offset + returned
	}
	if totalCount < minTotal {
		totalCount = minTotal
		accuracy = AccuracyLowerBound
	}

	var nextArgs map[string]any
	if hasMore && returned > 0 {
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
// When hasMore is true and returned > 0, total_count is set to
// offset + returned + 1 with AccuracyLowerBound so total_pages is at least
// current_page + 1 for full pages and never falsely reports page length as
// exact. When hasMore is true and returned == 0, neither a higher total count
// nor a non-advancing next_args is fabricated (total_count is 0 with
// AccuracyLowerBound and next_args is omitted; callers with a known matched
// floor may apply WithMinTotalCount).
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
	case hasMore && returned > 0:
		totalCount = offset + returned + 1
		accuracy = AccuracyLowerBound
		nextArgs = map[string]any{"offset": offset + returned}
	case hasMore:
		totalCount = 0
		accuracy = AccuracyLowerBound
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
// separate total-count query was executed and hasMore implies a (limit+1)-th
// matching row was observed.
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
	return CursorLowerBoundScan(returned, limit, hasCursor, hasMore, hasMore, nextArgs, suggestedRollupTool)
}

// CursorLowerBoundScan builds canonical keyset-cursor pagination metadata for
// bounded scans where hasMore may be true without having observed an extra
// matching row (for example when a bounded scan cap stopped early before
// locating a (limit+1)-th match).
//
// When !hasCursor && !hasMore, total_count equals returned with AccuracyExact.
// Otherwise accuracy is AccuracyLowerBound, and total_count adds +1 only when
// both hasMore and observedMore are true; scan-capped pages with no observed
// extra match report total_count equal to returned.
func CursorLowerBoundScan(
	returned int,
	limit int,
	hasCursor bool,
	hasMore bool,
	observedMore bool,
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
	case hasMore && observedMore:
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

// OffsetPageLowerBound builds offset-mode metadata for a route whose offset
// counts a different unit than the items it returns, such as fingerprint
// groups or raw edge rows paged into suppressed or deduplicated findings.
// offset + returned would mix units and can exceed the true item total, so
// total_count is only the items this page proves exist: returned. hasMore
// means more source units remain, which may all be suppressed or duplicates,
// so it adds nothing to the floor. Accuracy is exact only on a complete first
// page. next_args is left nil because the continuation offset is in the
// source unit the caller owns; the caller sets it.
func OffsetPageLowerBound(
	returned int,
	limit int,
	offset int,
	hasMore bool,
	suggestedRollupTool string,
) Metadata {
	returned = clampNonNegative(returned)
	limit = clampNonNegative(limit)
	offset = clampNonNegative(offset)

	totalCount := returned
	accuracy := AccuracyLowerBound
	if offset == 0 && !hasMore {
		accuracy = AccuracyExact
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
		SuggestedRollupTool: suggestedRollupTool,
	}
}
