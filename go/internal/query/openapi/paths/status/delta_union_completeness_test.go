// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDeltaUnionCompletenessOpenAPIContract pins the OpenAPI lockstep for
// #11734: GET /api/v0/admin/delta-union/completeness documents the
// fact-rows cap refusal in the operation description. Past the scope,
// repository, or fact-rows cap the call fails loudly instead of paging
// silently, and a filter past the cap answers 500 with the
// narrow-the-filter text.
func TestDeltaUnionCompletenessOpenAPIContract(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(DeltaUnionCompleteness)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("DeltaUnionCompleteness fragment is not valid JSON: %v", err)
	}

	route, ok := doc["/api/v0/admin/delta-union/completeness"].(map[string]any)
	if !ok {
		t.Fatalf("DeltaUnionCompleteness missing /api/v0/admin/delta-union/completeness")
	}
	get, ok := route["get"].(map[string]any)
	if !ok {
		t.Fatalf("/api/v0/admin/delta-union/completeness missing get")
	}

	routeDesc, _ := get["description"].(string)
	const wantFirst = "Past the scope, repository, or fact-rows cap the call fails loudly instead of paging silently"
	if !strings.Contains(routeDesc, wantFirst) {
		t.Errorf("/api/v0/admin/delta-union/completeness description missing %q", wantFirst)
	}
	const want = "a filter past the scope, repository, or fact-rows cap answers 500 with the narrow-the-filter text"
	if !strings.Contains(routeDesc, want) {
		t.Errorf("/api/v0/admin/delta-union/completeness description missing %q", want)
	}
}
