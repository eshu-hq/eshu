// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

// offsetForwardingTools are the #12746 tools whose input schema declares a
// bounded offset; each dispatcher must forward it to the route body.
var offsetForwardingTools = []string{
	"dispatch_taint_path", "dispatch_reaching_def", "dispatch_cfg_summary", "dispatch_pdg_summary",
	"find_dead_code", "find_cross_repo_dead_code", "find_most_complex_functions",
	"trace_route_callers", "execute_cypher_query", "visualize_graph_query",
	"search_registry_bundles", "execute_language_query", "resolve_entity",
	"search_semantic_context", "compare_code_paths", "report_code_divergence",
}

func TestOffsetSchemaToolsForwardOffset(t *testing.T) {
	t.Parallel()
	schemas := map[string]map[string]any{}
	for _, tool := range ReadOnlyTools() {
		schema, _ := tool.InputSchema.(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		schemas[tool.Name] = properties
	}
	for _, name := range offsetForwardingTools {
		offset, ok := schemas[name]["offset"].(map[string]any)
		if !ok {
			t.Errorf("%s input schema has no offset property", name)
			continue
		}
		if offset["type"] != "integer" || offset["minimum"] != 0 || offset["default"] != 0 {
			t.Errorf("%s offset schema = %#v, want integer, minimum 0, default 0", name, offset)
		}
		if maximum, _ := offset["maximum"].(int); maximum <= 0 {
			t.Errorf("%s offset schema maximum = %#v, want a positive bound", name, offset["maximum"])
		}

		args := map[string]any{
			"repo_id": "repo-1", "path": "/x", "name": "api", "query": "q", "cypher_query": "MATCH (n) RETURN n ORDER BY n.id",
			"language": "go", "entity_type": "function", "start": "a", "end": "b", "offset": float64(4),
		}
		got, err := resolveRoute(name, args)
		if err != nil {
			t.Errorf("resolveRoute(%s) error = %v", name, err)
			continue
		}
		body, _ := got.Body.(map[string]any)
		if body["offset"] != 4 {
			t.Errorf("%s body offset = %#v, want 4", name, body["offset"])
		}
		delete(args, "offset")
		got, _ = resolveRoute(name, args)
		if body, _ := got.Body.(map[string]any); body != nil {
			if _, present := body["offset"]; present {
				t.Errorf("%s body carries offset %#v when the caller sent none", name, body["offset"])
			}
		}
	}
}
