// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import "testing"

func TestEntityMetadataPropertiesExcludesExactResolutionAnalysisKeys(t *testing.T) {
	t.Parallel()

	row := map[string]any{
		"entity_metadata": map[string]any{
			"dead_code_root_kinds":                     []string{"go.gin_handler"},
			"exactness_blockers":                       []string{"go_reflection_unresolved"},
			"exact_resolution_covered":                 true,
			"exact_resolution_source":                  "go_types",
			"scope_exactness_blockers":                 []string{"go_reflection_unresolved"},
			"implemented_interfaces_resolution_method": "scip",
			"scip_symbol":                              "scip-go gomod example.com/app v0.0.0 app/Serve().",
		},
	}

	props := EntityMetadataProperties(row)
	for _, banned := range []string{
		"dead_code_root_kinds",
		"exactness_blockers",
		"exact_resolution_covered",
		"exact_resolution_source",
		"scope_exactness_blockers",
		"implemented_interfaces_resolution_method",
	} {
		if _, leaked := props[banned]; leaked {
			t.Errorf("reserved analysis key %q leaked into Neo4j EntityMetadataProperties: %#v", banned, props[banned])
		}
	}
	if got, want := props["scip_symbol"], "scip-go gomod example.com/app v0.0.0 app/Serve()."; got != want {
		t.Errorf("scip_symbol = %#v, want %q", got, want)
	}
}
