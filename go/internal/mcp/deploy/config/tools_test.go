// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "testing"

func TestToolsRegistersClosedDeploymentConfigSchema(t *testing.T) {
	t.Parallel()
	tools := Tools()
	if len(tools) != 1 || tools[0].Name != ToolName {
		t.Fatalf("Tools() = %+v, want single %q tool", tools, ToolName)
	}
	schema, ok := tools[0].InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema has type %T, want map[string]any", tools[0].InputSchema)
	}
	if schema["additionalProperties"] != false {
		t.Fatalf("additionalProperties = %#v, want false", schema["additionalProperties"])
	}
}
