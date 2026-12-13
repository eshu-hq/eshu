// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownershiptools

import (
	"slices"
	"testing"
)

func TestToolsDefinesResolveResourceOwners(t *testing.T) {
	t.Parallel()

	tools := Tools()
	if len(tools) != 1 {
		t.Fatalf("len(Tools()) = %d, want 1", len(tools))
	}
	tool := tools[0]
	if tool.Name != "resolve_resource_owners" {
		t.Fatalf("tool.Name = %q, want resolve_resource_owners", tool.Name)
	}
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema = %T, want map[string]any", tool.InputSchema)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("InputSchema missing properties: %#v", tool.InputSchema)
	}
	resources, ok := props["resources"].(map[string]any)
	if !ok {
		t.Fatalf("InputSchema missing resources property: %#v", props)
	}
	if got := resources["maxItems"]; got != 100 {
		t.Fatalf("resources.maxItems = %v, want 100", got)
	}
	if _, forbidden := resources["minItems"]; forbidden {
		t.Fatalf("resources must not set minItems (rejected by MCP router validator): %#v", resources)
	}
	req, _ := schema["required"].([]string)
	if !slices.Equal(req, []string{"resources"}) {
		t.Fatalf("required = %v, want [resources]", req)
	}
}

func TestToolsDeclarePageWindowBounds(t *testing.T) {
	t.Parallel()

	schema, _ := Tools()[0].InputSchema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	limit, ok := props["limit"].(map[string]any)
	if !ok {
		t.Fatalf("InputSchema missing limit property: %#v", props)
	}
	if limit["type"] != "integer" || limit["minimum"] != 1 || limit["maximum"] != 100 || limit["default"] != 100 {
		t.Fatalf("limit = %#v, want integer min 1 max 100 default 100", limit)
	}
	offset, ok := props["offset"].(map[string]any)
	if !ok {
		t.Fatalf("InputSchema missing offset property: %#v", props)
	}
	if offset["type"] != "integer" || offset["minimum"] != 0 || offset["default"] != 0 {
		t.Fatalf("offset = %#v, want integer min 0 default 0", offset)
	}
	req, _ := schema["required"].([]string)
	if !slices.Equal(req, []string{"resources"}) {
		t.Fatalf("required = %v, want [resources]", req)
	}
}
