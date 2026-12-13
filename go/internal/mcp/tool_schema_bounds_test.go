// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

// TestPagingArgumentSchemaBounds pins the advertised limit and offset bounds to
// what each handler enforces. maximum is the handler's own page cap. No offset
// here has a handler ceiling, so offset carries a minimum only.
func TestPagingArgumentSchemaBounds(t *testing.T) {
	t.Parallel()
	const none = -1
	tests := []struct {
		tool       string
		maximum    int
		defaultVal int
		offset     bool
	}{
		{tool: "list_component_extensions", maximum: 500, defaultVal: 100},
		{tool: "list_collector_extraction_readiness", maximum: 500, defaultVal: 100},
		{tool: "list_fact_schema_versions", maximum: 500, defaultVal: 200},
		{tool: "list_dead_letter_work_items", maximum: 500, defaultVal: none},
		{tool: "list_reducer_input_invalid_facts", maximum: 500, defaultVal: none},
		{tool: "list_changed_since_poisoned_links", maximum: 500, defaultVal: none},
		{tool: "get_surface_inventory", maximum: 1000, defaultVal: 200, offset: true},
		{tool: "find_dead_iac", maximum: 500, defaultVal: 100, offset: true},
		{tool: "find_unmanaged_resources", maximum: 500, defaultVal: 100, offset: true},
		{tool: "propose_terraform_import_plan", maximum: 500, defaultVal: 100, offset: true},
		{tool: "list_terraform_config_state_drift_findings", maximum: 500, defaultVal: 100, offset: true},
		{tool: "find_unmanaged_resource_owners", maximum: 500, defaultVal: 100, offset: true},
		{tool: "compose_replatforming_plan", maximum: 500, defaultVal: 100, offset: true},
		{tool: "get_replatforming_rollups", maximum: 500, defaultVal: 100, offset: true},
		{tool: "list_service_api_endpoints", maximum: 100, defaultVal: 50, offset: true},
		{tool: "list_service_downstream_consumers", maximum: 100, defaultVal: 50},
	}
	registry := make(map[string]ToolDefinition)
	for _, tool := range ReadOnlyTools() {
		registry[tool.Name] = tool
	}
	property := func(t *testing.T, tool, name string) map[string]any {
		t.Helper()
		schema, ok := registry[tool].InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s: schema is %T", tool, registry[tool].InputSchema)
		}
		properties, _ := schema["properties"].(map[string]any)
		property, ok := properties[name].(map[string]any)
		if !ok {
			t.Fatalf("%s: no %s property", tool, name)
		}
		return property
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			t.Parallel()
			limit := property(t, tt.tool, "limit")
			if limit["type"] != "integer" || limit["minimum"] != 1 || limit["maximum"] != tt.maximum {
				t.Errorf("limit = type %v min %v max %v, want integer 1 %d", limit["type"], limit["minimum"], limit["maximum"], tt.maximum)
			}
			if tt.defaultVal != none && limit["default"] != tt.defaultVal {
				t.Errorf("limit default = %v, want %d", limit["default"], tt.defaultVal)
			}
			if tt.offset {
				offset := property(t, tt.tool, "offset")
				if offset["type"] != "integer" || offset["minimum"] != 0 {
					t.Errorf("offset = type %v min %v, want integer 0", offset["type"], offset["minimum"])
				}
			}
		})
	}
}
