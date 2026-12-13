// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	adminQueryDefaultLimit         = 100
	adminQueryMaxLimit             = 500
	decisionEvidenceMaxPerDecision = 50
)

// PaginationMetadata mirrors go/internal/query/pagination.Metadata without
// importing internal packages, keeping go/apilib stdlib-only.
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

func paginationOffsetLowerBound(returned, limit, offset int, hasMore bool) PaginationMetadata {
	if returned < 0 {
		returned = 0
	}
	if limit < 0 {
		limit = 0
	}
	if offset < 0 {
		offset = 0
	}
	var (
		totalCount int
		accuracy   string
		nextArgs   map[string]any
	)
	switch {
	case hasMore && returned > 0:
		totalCount = offset + returned + 1
		accuracy = "lower_bound"
		nextArgs = map[string]any{"offset": offset + returned}
	case hasMore:
		totalCount = 0
		accuracy = "lower_bound"
	case offset == 0 || returned > 0:
		totalCount = offset + returned
		accuracy = "exact"
	default:
		totalCount = 0
		accuracy = "lower_bound"
	}
	return PaginationMetadata{
		Mode:               "offset",
		Returned:           returned,
		Limit:              limit,
		TotalCount:         totalCount,
		TotalCountAccuracy: accuracy,
		TotalPages:         calcTotalPages(totalCount, limit),
		CurrentPage:        calcOffsetCurrentPage(offset, limit),
		HasMore:            hasMore,
		NextArgs:           nextArgs,
	}
}

func paginationCursorLowerBound(returned, limit int, hasCursor, hasMore bool, nextArgs map[string]any) PaginationMetadata {
	if returned < 0 {
		returned = 0
	}
	if limit < 0 {
		limit = 0
	}
	var (
		totalCount int
		accuracy   string
	)
	switch {
	case !hasCursor && !hasMore:
		totalCount = returned
		accuracy = "exact"
	case hasMore:
		totalCount = returned + 1
		accuracy = "lower_bound"
	default:
		totalCount = returned
		accuracy = "lower_bound"
	}
	currentPage := 1
	if hasCursor {
		currentPage = 0
	}
	var clonedNext map[string]any
	if hasMore && len(nextArgs) > 0 {
		clonedNext = make(map[string]any, len(nextArgs))
		for k, v := range nextArgs {
			clonedNext[k] = v
		}
	}
	return PaginationMetadata{
		Mode:               "cursor",
		Returned:           returned,
		Limit:              limit,
		TotalCount:         totalCount,
		TotalCountAccuracy: accuracy,
		TotalPages:         calcTotalPages(totalCount, limit),
		CurrentPage:        currentPage,
		HasMore:            hasMore,
		NextArgs:           clonedNext,
	}
}

// PaginationOffsetExact constructs canonical exact-total offset pagination metadata.
func PaginationOffsetExact(returned, limit, offset, totalCount int, hasMore bool) PaginationMetadata {
	if returned < 0 {
		returned = 0
	}
	if limit < 0 {
		limit = 0
	}
	if offset < 0 {
		offset = 0
	}
	if totalCount < 0 {
		totalCount = 0
	}
	accuracy := "exact"
	minTotal := 0
	switch {
	case hasMore && returned > 0:
		minTotal = offset + returned + 1
	case returned > 0:
		minTotal = offset + returned
	}
	if totalCount < minTotal {
		totalCount = minTotal
		accuracy = "lower_bound"
	}
	var nextArgs map[string]any
	if hasMore && returned > 0 {
		nextArgs = map[string]any{"offset": offset + returned}
	}
	return PaginationMetadata{
		Mode:               "offset",
		Returned:           returned,
		Limit:              limit,
		TotalCount:         totalCount,
		TotalCountAccuracy: accuracy,
		TotalPages:         calcTotalPages(totalCount, limit),
		CurrentPage:        calcOffsetCurrentPage(offset, limit),
		HasMore:            hasMore,
		NextArgs:           nextArgs,
	}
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

func nextOffsetPtr(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}

// validateBodyLimitOffset validates JSON body limit/offset where omitted (0)
// limit resolves to defaultLimit and negative or > maxLimit fails closed.
func validateBodyLimitOffset(limit, offset, defaultLimit, maxLimit int) (int, int, string) {
	if limit < 0 {
		return 0, 0, fmt.Sprintf("limit must be between 1 and %d", maxLimit)
	}
	if limit == 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		return 0, 0, fmt.Sprintf("limit must be <= %d", maxLimit)
	}
	if offset < 0 {
		return 0, 0, "offset must be >= 0"
	}
	return limit, offset, ""
}

// ParseQueryLimitOffset parses optional ?limit= and ?offset= query parameters.
func ParseQueryLimitOffset(r *http.Request, defaultLimit, maxLimit int) (int, int, string) {
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > maxLimit {
			return 0, 0, fmt.Sprintf("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, "offset must be a non-negative integer"
		}
		offset = v
	}
	return limit, offset, ""
}
