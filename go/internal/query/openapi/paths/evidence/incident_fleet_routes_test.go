// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIncidentFleetFragmentDeclaresEveryRoute(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(IncidentFleet), ",")
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("IncidentFleet is not valid JSON: %v", err)
	}
	wantRoutes := map[string]struct {
		responseKey string
		params      []string
	}{
		"/api/v0/incidents": {
			responseKey: "incidents",
			params: []string{
				"q", "provider", "status", "severity", "urgency",
				"service_id", "service_name", "escalation_policy_id",
				"team_id", "scope_id", "since", "until", "cursor", "limit",
			},
		},
		"/api/v0/incidents/services": {
			responseKey: "services",
			params: []string{
				"q", "service_id", "escalation_policy_id", "team_id",
				"service_type", "scope_id", "cursor", "limit",
			},
		},
		"/api/v0/incidents/escalation-policies": {
			responseKey: "escalation_policies",
			params:      []string{"q", "service_id", "team_id", "scope_id", "cursor", "limit"},
		},
		"/api/v0/incidents/oncall": {
			responseKey: "schedules",
			params: []string{
				"q", "schedule_id", "escalation_policy_id", "service_id",
				"team_id", "scope_id", "cursor", "limit",
			},
		},
	}
	if len(doc) != len(wantRoutes) {
		t.Fatalf("IncidentFleet declares %d paths, want %d", len(doc), len(wantRoutes))
	}
	for path, want := range wantRoutes {
		get, ok := doc[path]["get"]
		if !ok {
			t.Fatalf("IncidentFleet missing GET %s", path)
		}
		gotParams := map[string]bool{}
		for _, raw := range get["parameters"].([]any) {
			p, _ := raw.(map[string]any)
			if name, ok := p["name"].(string); ok {
				gotParams[name] = true
			}
		}
		for _, param := range want.params {
			if !gotParams[param] {
				t.Errorf("GET %s missing query parameter %q", path, param)
			}
		}
		resp200 := get["responses"].(map[string]any)["200"].(map[string]any)
		schema := resp200["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		props := schema["properties"].(map[string]any)
		for _, key := range []string{want.responseKey, "count", "limit", "truncated", "next_cursor"} {
			if _, ok := props[key]; !ok {
				t.Errorf("GET %s 200 response missing property %q", path, key)
			}
		}
	}
}
