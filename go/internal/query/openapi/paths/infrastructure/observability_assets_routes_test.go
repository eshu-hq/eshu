// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestObservabilityAssetsFragmentDeclaresEveryRoute(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(ObservabilityAssets), ",")
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("ObservabilityAssets is not valid JSON: %v", err)
	}
	wantRoutes := map[string]string{
		"/api/v0/observability/dashboards": "dashboards",
		"/api/v0/observability/rules":      "rules",
		"/api/v0/observability/signals":    "signals",
	}
	if len(doc) != len(wantRoutes) {
		t.Fatalf("ObservabilityAssets declares %d paths, want %d", len(doc), len(wantRoutes))
	}
	wantParams := []string{
		"q", "provider", "state", "severity", "namespace", "service_name",
		"scope_id", "asset_kind", "workload_id", "repo_id",
		"pagerduty_service_id", "limit", "cursor",
	}
	for path, responseKey := range wantRoutes {
		get, ok := doc[path]["get"]
		if !ok {
			t.Fatalf("ObservabilityAssets missing GET %s", path)
		}
		params := map[string]bool{}
		for _, raw := range get["parameters"].([]any) {
			p, _ := raw.(map[string]any)
			if name, ok := p["name"].(string); ok {
				params[name] = true
			}
		}
		for _, wantParam := range wantParams {
			if !params[wantParam] {
				t.Errorf("GET %s missing query parameter %q", path, wantParam)
			}
		}
		resp200 := get["responses"].(map[string]any)["200"].(map[string]any)
		schema := resp200["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		props := schema["properties"].(map[string]any)
		for _, key := range []string{responseKey, "count", "limit", "truncated", "next_cursor"} {
			if _, ok := props[key]; !ok {
				t.Errorf("GET %s 200 response missing property %q", path, key)
			}
		}
	}
}
