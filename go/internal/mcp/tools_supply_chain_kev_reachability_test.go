// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"testing"
)

// Lane 2A sibling (#12259): the KEV and reachability rank filters are
// first-class arguments of the three impact MCP tools, matching the HTTP
// query parameters the routes forward.
func TestSupplyChainImpactToolsDocumentKEVAndReachability(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"list_supply_chain_impact_findings",
		"count_supply_chain_impact_findings",
		"get_supply_chain_impact_inventory",
	} {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tool := requireToolDefinition(t, name)
			schema, _ := tool.InputSchema.(map[string]any)
			properties, _ := schema["properties"].(map[string]any)

			kev, ok := properties["kev"].(map[string]any)
			if !ok {
				t.Fatalf("%s schema missing kev", name)
			}
			if kev["type"] != "boolean" {
				t.Fatalf("%s kev.type = %#v, want boolean", name, kev["type"])
			}

			reachability, ok := properties["reachability"].(map[string]any)
			if !ok {
				t.Fatalf("%s schema missing reachability", name)
			}
			enum, ok := reachability["enum"].([]string)
			if !ok {
				t.Fatalf("%s reachability.enum = %T, want []string", name, reachability["enum"])
			}
			if !stringSetEqual(enum, []string{"reachable", "unreachable", "unknown"}) {
				t.Fatalf("%s reachability.enum = %#v, want the closed filter vocabulary", name, enum)
			}
		})
	}
}
