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
// fragment: the operation id, scoped-token support, the query parameters
// the handler validates, and the pagination response properties.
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
	for _, want := range []string{"scope", "match", "include_summaries", "include_edges", "org", "include_stubs", "verbs", "exclude_tools", "limit", "cursor"} {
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
	// Navigate to the repository item schema and assert canonical ids.
	ok200, _ := responses["200"].(map[string]any)
	content, _ := ok200["content"].(map[string]any)
	appJSON, _ := content["application/json"].(map[string]any)
	schema, _ := appJSON["schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for _, want := range []string{"total_repos", "total_count", "has_more", "next_cursor", "truncated", "edges_truncated"} {
		if _, ok := props[want]; !ok {
			t.Errorf("response schema missing %q property (have %v)", want, props)
		}
	}
	reposSchema, _ := props["repositories"].(map[string]any)
	repoItem, _ := reposSchema["items"].(map[string]any)
	repoProps, _ := repoItem["properties"].(map[string]any)
	if _, ok := repoProps["id"]; !ok {
		t.Errorf("repository item schema missing \"id\" property (have %v)", repoProps)
	}
	if !containsString(repoItem["required"], "id") {
		t.Errorf("repository item required missing \"id\" (have %v)", repoItem["required"])
	}
	if containsString(repoItem["required"], "edges") {
		t.Errorf("repository item required must not list \"edges\"; include_edges=false omits it (have %v)", repoItem["required"])
	}
	edgesSchema, _ := repoProps["edges"].(map[string]any)
	edgeItem, _ := edgesSchema["items"].(map[string]any)
	edgeProps, _ := edgeItem["properties"].(map[string]any)
	if _, ok := edgeProps["target_id"]; !ok {
		t.Errorf("edge item schema missing \"target_id\" property (have %v)", edgeProps)
	}
	if !containsString(edgeItem["required"], "target_id") {
		t.Errorf("edge item required missing \"target_id\" (have %v)", edgeItem["required"])
	}
}

func containsString(raw any, want string) bool {
	items, _ := raw.([]any)
	for _, item := range items {
		if s, _ := item.(string); s == want {
			return true
		}
	}
	return false
}
