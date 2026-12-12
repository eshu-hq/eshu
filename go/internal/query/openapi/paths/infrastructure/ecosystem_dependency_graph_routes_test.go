// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRoutesFragmentDeclaresEcosystemDependencyGraph pins the published
// contract of GET /api/v0/ecosystem/dependency-graph inside the Routes
// fragment: the operation id, scoped-token support, and the three query
// parameters the handler validates.
func TestRoutesFragmentDeclaresEcosystemDependencyGraph(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes is not valid JSON: %v", err)
	}
	get, ok := doc["/api/v0/ecosystem/dependency-graph"]["get"]
	if !ok {
		t.Fatal("Routes missing GET /api/v0/ecosystem/dependency-graph")
	}
	if got := get["operationId"]; got != "getEcosystemDependencyGraph" {
		t.Fatalf("operationId = %v, want getEcosystemDependencyGraph", got)
	}
	if got := get["x-scoped-token-support"]; got != true {
		t.Fatalf("x-scoped-token-support = %v, want true", got)
	}
	params, _ := get["parameters"].([]any)
	names := make(map[string]bool, len(params))
	for _, raw := range params {
		param, _ := raw.(map[string]any)
		if name, _ := param["name"].(string); name != "" {
			names[name] = true
		}
	}
	for _, want := range []string{"scope", "match", "include_summaries"} {
		if !names[want] {
			t.Errorf("parameters missing %q (have %v)", want, names)
		}
	}
	responses, _ := get["responses"].(map[string]any)
	for _, code := range []string{"200", "400", "403", "500", "501", "503", "504"} {
		if _, ok := responses[code]; !ok {
			t.Errorf("responses missing %s", code)
		}
	}
}
