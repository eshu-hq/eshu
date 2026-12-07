// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"testing"
)

// Lane 2A sibling (#12259): the kev and reachability rank filters are
// documented query parameters of the findings list, the count, and the
// inventory paths, matching the handler contract.
func TestContractShapesImpactKEVReachabilityParams(t *testing.T) {
	t.Parallel()

	cases := []struct {
		fragment string
		where    string
		path     string
	}{
		{impactFindings, "impactFindings", "/api/v0/supply-chain/impact/findings"},
		{ImpactAggregate, "ImpactAggregate count", "/api/v0/supply-chain/impact/findings/count"},
		{ImpactAggregate, "ImpactAggregate inventory", "/api/v0/supply-chain/impact/inventory"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.where+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			doc := lane2Fragment(t, tc.fragment, tc.where)
			route, ok := doc[tc.path].(map[string]any)
			if !ok {
				t.Fatalf("fragment paths missing %s", tc.path)
			}
			op := lane2Child(t, route, "get", tc.path)
			raw, ok := op["parameters"].([]any)
			if !ok {
				t.Fatalf("%s get has no parameters list", tc.path)
			}
			byName := map[string]map[string]any{}
			for _, entry := range raw {
				param, ok := entry.(map[string]any)
				if !ok {
					t.Fatalf("%s get parameter is %T, want object", tc.path, entry)
				}
				name, _ := param["name"].(string)
				byName[name] = param
			}
			kev, ok := byName["kev"]
			if !ok {
				t.Fatalf("%s get documents no kev parameter", tc.path)
			}
			if got := paramSchemaType(t, tc.path, kev); got != "boolean" {
				t.Fatalf("%s kev schema type = %q, want boolean", tc.path, got)
			}
			reachability, ok := byName["reachability"]
			if !ok {
				t.Fatalf("%s get documents no reachability parameter", tc.path)
			}
			if got := paramSchemaType(t, tc.path, reachability); got != "string" {
				t.Fatalf("%s reachability schema type = %q, want string", tc.path, got)
			}
			schema, _ := reachability["schema"].(map[string]any)
			enum, ok := schema["enum"].([]any)
			if !ok || len(enum) != 3 {
				t.Fatalf("%s reachability enum = %#v, want the three closed values", tc.path, schema["enum"])
			}
		})
	}
}

func paramSchemaType(t *testing.T, where string, param map[string]any) string {
	t.Helper()
	schema, ok := param["schema"].(map[string]any)
	if !ok {
		t.Fatalf("%s parameter has no schema object", where)
	}
	typ, _ := schema["type"].(string)
	return typ
}
