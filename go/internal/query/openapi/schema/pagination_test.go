// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPaginationMetadataComponentValidJSON(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(PaginationMetadataComponent), ",") + "}"
	var parsed map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal PaginationMetadataComponent: %v", err)
	}
	meta, ok := parsed["PaginationMetadata"]
	if !ok {
		t.Fatal("missing PaginationMetadata schema entry")
	}
	props, ok := meta["properties"].(map[string]any)
	if !ok {
		t.Fatal("PaginationMetadata missing properties")
	}
	for _, key := range []string{
		"mode", "returned", "limit", "total_count", "total_count_accuracy",
		"total_pages", "current_page", "has_more", "next_args", "suggested_rollup_tool",
	} {
		if _, exists := props[key]; !exists {
			t.Errorf("PaginationMetadata missing property %q", key)
		}
	}
}
