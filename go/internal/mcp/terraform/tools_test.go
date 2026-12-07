// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformtools

import "testing"

func TestToolsOrderAndSchemas(t *testing.T) {
	t.Parallel()

	tools := Tools()
	if len(tools) != 2 {
		t.Fatalf("len(Tools()) = %d, want 2", len(tools))
	}
	if tools[0].Name != ProvidersToolName || tools[1].Name != ModulesToolName {
		t.Fatalf("tool names = [%s, %s], want [%s, %s]",
			tools[0].Name, tools[1].Name, ProvidersToolName, ModulesToolName)
	}
	for _, tool := range tools {
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s InputSchema is %T, want map[string]any", tool.Name, tool.InputSchema)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s properties is %T, want map[string]any", tool.Name, schema["properties"])
		}
		limitProp, ok := props["limit"].(map[string]any)
		if !ok {
			t.Fatalf("%s limit property is %T, want map[string]any", tool.Name, props["limit"])
		}
		if got := limitProp["minimum"]; got != 1 {
			t.Fatalf("%s limit.minimum = %#v, want 1", tool.Name, got)
		}
		if got := limitProp["maximum"]; got != 200 {
			t.Fatalf("%s limit.maximum = %#v, want 200", tool.Name, got)
		}
	}
}
