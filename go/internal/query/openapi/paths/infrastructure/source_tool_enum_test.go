// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/sourcetool"
)

// sourceToolEnums walks the decoded Routes fragment and returns every enum
// declared directly under a property named source_tool.
func sourceToolEnums(node any, out *[][]string) {
	switch typed := node.(type) {
	case map[string]any:
		for key, value := range typed {
			if property, ok := value.(map[string]any); ok && key == "source_tool" {
				if enum, ok := property["enum"].([]any); ok {
					values := make([]string, 0, len(enum))
					for _, item := range enum {
						values = append(values, item.(string))
					}
					*out = append(*out, values)
				}
			}
			sourceToolEnums(value, out)
		}
	case []any:
		for _, item := range typed {
			sourceToolEnums(item, out)
		}
	}
}

// TestRoutesSourceToolEnumMatchesTheCanonicalVocabulary keeps the published
// source_tool filter enum equal to sourcetool.Canonical. A token the edge
// writers can stamp but the OpenAPI enum omits makes a strict client reject
// a value the API itself returns; crossplane (issue #12641) was the case that
// motivated pinning this.
func TestRoutesSourceToolEnumMatchesTheCanonicalVocabulary(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes+Relationships), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes+Relationships is not valid JSON: %v", err)
	}
	var enums [][]string
	sourceToolEnums(doc, &enums)
	if len(enums) == 0 {
		t.Fatal("Routes declares no source_tool enum; the filter vocabulary is unpinned")
	}

	want := append([]string(nil), sourcetool.Canonical...)
	sort.Strings(want)
	for _, enum := range enums {
		got := append([]string(nil), enum...)
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("source_tool enum = %v, want sourcetool.Canonical %v", got, want)
		}
	}
	var hasCrossplane, hasComposer bool
	for _, token := range enums[0] {
		hasCrossplane = hasCrossplane || token == "crossplane"
		hasComposer = hasComposer || token == "composer"
	}
	if !hasCrossplane {
		t.Errorf("source_tool enum %v omits crossplane", enums[0])
	}
	if !hasComposer {
		t.Errorf("source_tool enum %v omits composer", enums[0])
	}
}

// TestRoutesRelationshipEdgesDeclaresCursorAndHasMore pins the keyset cursor
// request field and has_more/next_cursor response fields on
// POST /api/v0/relationships/edges directly in the infrastructure fragment,
// plus the additive endpoint-context fields on each edge item.
func TestRoutesRelationshipEdgesDeclaresCursorAndHasMore(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes+Relationships), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes+Relationships is not valid JSON: %v", err)
	}
	post := doc["/api/v0/relationships/edges"].(map[string]any)["post"].(map[string]any)
	reqProps := post["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	if _, ok := reqProps["cursor"]; !ok {
		t.Fatal("POST /api/v0/relationships/edges requestBody schema missing cursor")
	}
	respProps := post["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"has_more", "next_cursor", "truncated"} {
		if _, ok := respProps[field]; !ok {
			t.Fatalf("POST /api/v0/relationships/edges 200 schema missing %q", field)
		}
	}
	itemProps := respProps["edges"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"source_label", "source_repo_id", "source_file_path", "target_label", "target_repo_id", "target_file_path"} {
		if _, ok := itemProps[field]; !ok {
			t.Fatalf("POST /api/v0/relationships/edges edges[] schema missing %q", field)
		}
	}
	if strings.Contains(Routes, "/api/v0/relationships/edges") {
		t.Fatal("relationships paths must live only in the Relationships fragment")
	}
}
