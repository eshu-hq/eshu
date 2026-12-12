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

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes is not valid JSON: %v", err)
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
	var hasCrossplane bool
	for _, token := range enums[0] {
		hasCrossplane = hasCrossplane || token == "crossplane"
	}
	if !hasCrossplane {
		t.Errorf("source_tool enum %v omits crossplane", enums[0])
	}
}
