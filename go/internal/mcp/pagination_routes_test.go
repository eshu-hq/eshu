// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

func TestPaginationRouteForwarding(t *testing.T) {
	t.Parallel()

	queryCases := []struct {
		tool   string
		args   map[string]any
		path   string
		limit  string
		offset string
	}{
		{"list_collectors", map[string]any{"limit": float64(25), "offset": float64(50)}, "/api/v0/status/collectors", "25", "50"},
		{"list_ingesters", map[string]any{"limit": float64(10), "offset": float64(2)}, "/api/v0/status/ingesters", "10", "2"},
		{"get_collector_readiness", map[string]any{"limit": float64(15), "offset": float64(5)}, "/api/v0/status/collector-readiness", "15", "5"},
		{"list_component_extensions", map[string]any{"limit": float64(20), "offset": float64(40)}, "/api/v0/component-extensions", "20", "40"},
		{"list_collector_extraction_readiness", map[string]any{"limit": float64(12), "offset": float64(3)}, "/api/v0/collector-extraction-readiness", "12", "3"},
		{"list_fact_schema_versions", map[string]any{"limit": float64(30), "offset": float64(60)}, "/api/v0/fact-schema-versions", "30", "60"},
		{"export_deployable_unit_packet", map[string]any{"scope_id": "s", "generation_id": "g", "limit": float64(40), "offset": float64(10)}, "/api/v0/investigations/deployable-unit/packet", "40", "10"},
	}
	for _, tc := range queryCases {
		route, err := resolveRoute(tc.tool, tc.args)
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v", tc.tool, err)
		}
		if route.Path != tc.path || route.Query["limit"] != tc.limit || route.Query["offset"] != tc.offset {
			t.Fatalf("%s -> path=%q query=%v, want path=%q limit=%s offset=%s", tc.tool, route.Path, route.Query, tc.path, tc.limit, tc.offset)
		}
	}

	dl, err := resolveRoute("list_dead_letter_work_items", map[string]any{"limit": float64(25), "offset": float64(10), "timeout_ms": float64(5000)})
	if err != nil {
		t.Fatalf("dead letters route error: %v", err)
	}
	if body := dl.Body.(map[string]any); body["offset"] != 10 {
		t.Fatalf("dead letters body offset = %#v, want 10", body["offset"])
	}

	inv, err := resolveRoute("list_reducer_input_invalid_facts", map[string]any{"scope_id": "s", "generation_id": "g", "limit": float64(25), "offset": float64(15), "timeout_ms": float64(5000)})
	if err != nil {
		t.Fatalf("input-invalid route error: %v", err)
	}
	if body := inv.Body.(map[string]any); body["offset"] != 15 {
		t.Fatalf("input-invalid body offset = %#v, want 15", body["offset"])
	}

	cmp, err := resolveRoute("compare_environments", map[string]any{"workload_id": "w", "left": "qa", "right": "prod", "limit": float64(20), "offset": float64(5)})
	if err != nil {
		t.Fatalf("compare_environments route error: %v", err)
	}
	if body := cmp.Body.(map[string]any); body["offset"] != 5 {
		t.Fatalf("compare_environments body offset = %#v, want 5", body["offset"])
	}
}
