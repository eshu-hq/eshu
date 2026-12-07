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
}
