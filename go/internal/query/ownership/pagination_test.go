// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// TestBuildEmptyGrantResponseCarriesExactPagination pins the #12746
// single-page contract on ownership/resolve: every selector answers in one
// bounded page, so pagination is exact with no continuation.
func TestBuildEmptyGrantResponseCarriesExactPagination(t *testing.T) {
	t.Parallel()
	resp := buildEmptyGrantResponse([]string{"svc-a", "svc-b"})
	page := resp.Pagination
	if page.Mode != pagination.ModeOffset || page.Returned != 2 || page.TotalCount != 2 {
		t.Fatalf("pagination = %+v, want offset mode with 2 returned of 2", page)
	}
	if page.TotalCountAccuracy != pagination.AccuracyExact || page.HasMore || page.NextArgs != nil {
		t.Fatalf("pagination = %+v, want exact, no more, no next_args", page)
	}
}
