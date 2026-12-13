// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// TestDocumentationFindingsResponseCursorPagination pins the #12746 cursor
// contract on documentation/findings: a page with next_cursor is truncated
// and resumes through next_args.cursor; a final page advertises nothing.
func TestDocumentationFindingsResponseCursorPagination(t *testing.T) {
	t.Parallel()
	more := documentationFindingsResponse(documentationFindingListReadModel{
		Findings: []map[string]any{{"finding_id": "f1"}}, NextCursor: "c2",
	}, documentationFindingFilter{Limit: 1})
	page := more["pagination"].(pagination.Metadata)
	if more["truncated"] != true || page.Mode != pagination.ModeCursor || page.NextArgs["cursor"] != "c2" {
		t.Fatalf("truncated = %#v pagination = %+v, want cursor continuation c2", more["truncated"], page)
	}
	last := documentationFindingsResponse(documentationFindingListReadModel{
		Findings: []map[string]any{{"finding_id": "f2"}},
	}, documentationFindingFilter{Limit: 1, Cursor: "c2"})
	page = last["pagination"].(pagination.Metadata)
	if last["truncated"] != false || page.HasMore || page.NextArgs != nil {
		t.Fatalf("truncated = %#v pagination = %+v, want terminal page", last["truncated"], page)
	}
}
