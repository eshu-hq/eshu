// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package paging_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/paging"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

func TestTrimmedOffsetPageResumesAtFirstDroppedRow(t *testing.T) {
	t.Parallel()
	prior := map[string]any{"mode": "offset", "limit": float64(50), "returned": float64(50), "has_more": false}
	got, ok := paging.Trimmed(prior, 12, 100, map[string]any{"offset": 112}).(pagination.Metadata)
	if !ok {
		t.Fatalf("Trimmed() type = %T, want pagination.Metadata", got)
	}
	if got.Returned != 12 || got.Limit != 50 || !got.HasMore || got.NextArgs["offset"] != 112 {
		t.Fatalf("Trimmed() = %+v, want 12 returned of limit 50, has_more, next_args offset 112", got)
	}
	if got.TotalCountAccuracy != pagination.AccuracyLowerBound || got.TotalCount != 113 {
		t.Fatalf("Trimmed() total = %d %s, want lower bound 113", got.TotalCount, got.TotalCountAccuracy)
	}
}

func TestTrimmedWithheldContinuationOmitsNextArgs(t *testing.T) {
	t.Parallel()
	prior := map[string]any{"mode": "offset", "limit": float64(50), "next_args": map[string]any{"offset": float64(150)}}
	got := paging.Trimmed(prior, 10, 100, nil).(pagination.Metadata)
	if got.NextArgs != nil || !got.HasMore {
		t.Fatalf("Trimmed() = %+v, want has_more with no stale next_args", got)
	}
}

func TestTrimmedCursorPageCarriesRemintedCursor(t *testing.T) {
	t.Parallel()
	prior := map[string]any{"mode": "cursor", "limit": float64(50), "current_page": float64(0)}
	got := paging.Trimmed(prior, 7, 0, map[string]any{"rank_cursor": "next"}).(pagination.Metadata)
	if got.Mode != pagination.ModeCursor || got.Returned != 7 || got.NextArgs["rank_cursor"] != "next" || got.CurrentPage != 0 {
		t.Fatalf("Trimmed() = %+v, want cursor page of 7 resuming at the re-minted cursor", got)
	}
}

func TestTrimmedLeavesNonBlockUntouched(t *testing.T) {
	t.Parallel()
	if got := paging.Trimmed("opaque", 1, 0, nil); got != "opaque" {
		t.Fatalf("Trimmed() = %#v, want the prior value unchanged", got)
	}
}
