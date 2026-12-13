// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package story

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

func storyRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"direction": "outgoing", "relationship_type": "CALLS",
			"target_id": "fn-" + string(rune('a'+i)), "target_name": "f",
		})
	}
	return rows
}

// TestDataWithholdsContinuationForTransitiveStory is the #12746 review P1-3
// regression: Validate refuses include_transitive with offset > 0, so a
// truncated transitive page must not advertise next_offset or next_args.
func TestDataWithholdsContinuationForTransitiveStory(t *testing.T) {
	t.Parallel()
	req := codemodel.RelationshipStoryRequest{Limit: 2, IncludeTransitive: true}
	got := Data(req, codemodel.RelationshipStoryResolution{}, storyRows(3))
	if got["truncated"] != true {
		t.Fatalf("truncated = %#v, want true", got["truncated"])
	}
	if got["next_offset"] != nil {
		t.Fatalf("next_offset = %#v, want nil for include_transitive", got["next_offset"])
	}
	if page := got["pagination"].(pagination.Metadata); page.NextArgs != nil {
		t.Fatalf("pagination.next_args = %#v, want nil for include_transitive", page.NextArgs)
	}
}

// TestDataAdvertisesContinuationForOneHopStory keeps the one-hop page's
// continuation: the next offset is the count served so far.
func TestDataAdvertisesContinuationForOneHopStory(t *testing.T) {
	t.Parallel()
	req := codemodel.RelationshipStoryRequest{Limit: 2}
	got := Data(req, codemodel.RelationshipStoryResolution{}, storyRows(3))
	if got["next_offset"] != 2 {
		t.Fatalf("next_offset = %#v, want 2", got["next_offset"])
	}
	if page := got["pagination"].(pagination.Metadata); page.NextArgs["offset"] != 2 {
		t.Fatalf("pagination.next_args = %#v, want offset 2", page.NextArgs)
	}
}
