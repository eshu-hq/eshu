// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// TestBuildEmptyGrantResponseCarriesExactPagination pins the offset/limit
// window on the empty-grant path: the page is exact, carries the requested
// limit, and only advertises a continuation when selectors remain.
func TestBuildEmptyGrantResponseCarriesExactPagination(t *testing.T) {
	t.Parallel()
	resp := buildEmptyGrantResponse([]string{"svc-a", "svc-b"}, resolveWindow{limit: MaxResources, total: 2})
	page := resp.Pagination
	if page.Mode != pagination.ModeOffset || page.Returned != 2 || page.TotalCount != 2 {
		t.Fatalf("pagination = %+v, want offset mode with 2 returned of 2", page)
	}
	if page.TotalCountAccuracy != pagination.AccuracyExact || page.HasMore || page.NextArgs != nil {
		t.Fatalf("pagination = %+v, want exact, no more, no next_args", page)
	}

	partial := buildEmptyGrantResponse([]string{"svc-a", "svc-b"}, resolveWindow{limit: 2, offset: 0, total: 5})
	if !partial.Pagination.HasMore || partial.Pagination.NextArgs["offset"] != 2 {
		t.Fatalf("pagination = %+v, want has_more with next offset 2", partial.Pagination)
	}
	if partial.Count != 2 || partial.UnresolvedCount != 2 {
		t.Fatalf("counts = %+v, want page-scoped count=2 unresolved=2", partial)
	}
}
