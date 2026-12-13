// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded request bodies (#11766): every inline
// application/json request schema below is strict-decoded by its handler
// through querycontract.ReadJSON (unknown field answers 400, trailing
// data answers 400), so it must declare additionalProperties:false, or
// the spec advertises bodies the handler rejects.
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	fragment := func(t *testing.T, raw, where string) map[string]any {
		t.Helper()
		trimmed := strings.TrimSpace(raw)
		trimmed = strings.TrimSuffix(trimmed, ",")
		var doc map[string]any
		if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
			t.Fatalf("%s: fragment is not valid JSON: %v", where, err)
		}
		return doc
	}

	doc := map[string]any{}
	for _, tc := range []struct {
		raw   string
		where string
	}{
		{Routes, "Routes"},
		{Compare, "Compare"},
		{Complexity, "Complexity"},
		{Graph, "Graph"},
		{Symbols, "Symbols"},
		{Divergence, "Divergence"},
		{Quality, "Quality"},
		{Security, "Security"},
		{RouteToCaller, "RouteToCaller"},
		{OwnershipResolve, "OwnershipResolve"},
	} {
		for path, node := range fragment(t, tc.raw, tc.where) {
			if _, dup := doc[path]; dup {
				t.Fatalf("%s: duplicate path key %q across fragments", tc.where, path)
			}
			doc[path] = node
		}
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	routes := []struct{ method, path string }{
		{"post", "/api/v0/code/search"},
		{"post", "/api/v0/code/language-query"},
		{"post", "/api/v0/code/relationships"},
		{"post", "/api/v0/code/relationships/story"},
		{"post", "/api/v0/code/call-chain"},
		{"post", "/api/v0/code/call-chain/compare"},
		{"post", "/api/v0/code/complexity"},
		{"post", "/api/v0/code/cypher"},
		{"post", "/api/v0/code/visualize"},
		{"post", "/api/v0/code/bundles"},
		{"post", "/api/v0/code/routes/callers"},
		{"post", "/api/v0/code/symbols/search"},
		{"post", "/api/v0/code/structure/inventory"},
		{"post", "/api/v0/code/imports/investigate"},
		{"post", "/api/v0/code/topics/investigate"},
		{"post", "/api/v0/code/call-graph/metrics"},
		{"post", "/api/v0/code/quality/inspect"},
		{"post", "/api/v0/code/divergence/findings"},
		{"post", "/api/v0/code/divergence/investigate"},
		{"post", "/api/v0/code/divergence/report"},
		{"post", "/api/v0/code/security/secrets/investigate"},
		{"post", "/api/v0/ownership/resolve"},
	}
	for _, route := range routes {
		node, ok := doc[route.path].(map[string]any)
		if !ok {
			t.Fatalf("fragments missing path %s", route.path)
		}
		op := child(t, node, route.method, route.path)
		body := child(t, op, "requestBody", route.path+" "+route.method)
		content := child(t, body, "content", route.path+" "+route.method)
		jsonBody := child(t, content, "application/json", route.path+" "+route.method)
		schema := child(t, jsonBody, "schema", route.path+" "+route.method)
		if ref, ok := schema["$ref"].(string); ok {
			t.Fatalf("%s %s: request schema is $ref %q, want the inline closed object", route.method, route.path, ref)
		}
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
	if !strings.Contains(Security, `"#/components/schemas/PaginationMetadata"`) {
		t.Fatal("code Security fragment missing PaginationMetadata $ref")
	}
}
