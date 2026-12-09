// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetestools

import (
	"testing"
)

func TestToolsOwnsDefinitionsInRegistrationOrder(t *testing.T) {
	t.Parallel()

	want := []string{
		"list_kubernetes_correlations",
		"list_kubernetes_resources",
		"count_kubernetes_resources",
		"get_kubernetes_topology",
	}
	tools := Tools()
	if len(tools) != len(want) {
		t.Fatalf("Tools() returned %d definitions, want %d", len(tools), len(want))
	}
	for i, name := range want {
		if tools[i].Name != name {
			t.Fatalf("Tools()[%d].Name = %q, want %q", i, tools[i].Name, name)
		}
	}
}
