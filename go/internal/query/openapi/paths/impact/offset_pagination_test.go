// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestImpactRoutesDocumentOffsetPagination pins the #12741 continuation
// contract: every bounded impact route accepts a request offset with the
// handler's exact bounds and answers with offset, next_offset, and the
// canonical PaginationMetadata block, so a client can page past the first
// limit rows instead of the offset being silently ignored or rejected.
func TestImpactRoutesDocumentOffsetPagination(t *testing.T) {
	t.Parallel()

	doc := map[string]any{}
	for _, tc := range []struct {
		raw   string
		where string
	}{
		{Routes, "Routes"},
		{Contract, "Contract"},
		{Rest, "Rest"},
		{HostBlastRadius, "HostBlastRadius"},
	} {
		var parsed map[string]any
		trimmed := strings.TrimSuffix(strings.TrimSpace(tc.raw), ",")
		if err := json.Unmarshal([]byte("{"+trimmed+"}"), &parsed); err != nil {
			t.Fatalf("%s: fragment is not valid JSON: %v", tc.where, err)
		}
		for path, node := range parsed {
			doc[path] = node
		}
	}

	object := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object %q", where, key)
		}
		return next
	}
	schemaOf := func(t *testing.T, path string, response bool) map[string]any {
		t.Helper()
		op := object(t, object(t, doc, path, "doc"), "post", path)
		var content map[string]any
		if response {
			content = object(t, object(t, object(t, op, "responses", path), "200", path), "content", path)
		} else {
			content = object(t, object(t, op, "requestBody", path), "content", path)
		}
		return object(t, object(t, content, "application/json", path), "schema", path)
	}

	routes := []struct {
		path      string
		maxOffset float64
		extra     []string
		// queryOffset marks the host dossier, which echoes the applied
		// offset inside its query object instead of at the top level.
		queryOffset bool
	}{
		{path: "/api/v0/impact/blast-radius", maxOffset: 10000},
		{path: "/api/v0/impact/change-surface", maxOffset: 10000},
		{path: "/api/v0/impact/change-surface/investigate", maxOffset: 10000},
		{path: "/api/v0/impact/pre-change", maxOffset: 10000},
		{
			path:      "/api/v0/impact/developer-change-plan",
			maxOffset: 10000,
			extra:     []string{"direct_impact", "transitive_impact", "impact_summary", "limit"},
		},
		{path: "/api/v0/impact/contracts", maxOffset: 10000},
		{path: "/api/v0/impact/entity-map", maxOffset: 10000},
		{path: "/api/v0/impact/trace-resource-to-code", maxOffset: 10000},
		{path: "/api/v0/impact/deployment-config-influence", maxOffset: 10000},
		{path: "/api/v0/impact/resource-investigation", maxOffset: 10000},
		{path: "/api/v0/impact/host-blast-radius", maxOffset: 200, queryOffset: true},
	}
	for _, route := range routes {
		request := object(t, schemaOf(t, route.path, false), "properties", route.path+" request")
		offset := object(t, request, "offset", route.path+" request")
		if offset["type"] != "integer" || offset["minimum"] != float64(0) || offset["maximum"] != route.maxOffset {
			t.Errorf("%s request offset = %#v, want integer 0..%v", route.path, offset, route.maxOffset)
		}

		response := object(t, schemaOf(t, route.path, true), "properties", route.path+" response")
		keys := append([]string{"next_offset", "pagination"}, route.extra...)
		if route.queryOffset {
			query := object(t, response, "query", route.path+" response")
			if desc, _ := query["description"].(string); !strings.Contains(desc, "offset") {
				t.Errorf("%s response query description = %q, want the echoed offset named", route.path, desc)
			}
		} else {
			keys = append(keys, "offset")
		}
		for _, key := range keys {
			if _, ok := response[key]; !ok {
				t.Errorf("%s response missing %q", route.path, key)
			}
		}
		if pagination, ok := response["pagination"].(map[string]any); ok {
			if got := pagination["$ref"]; got != "#/components/schemas/PaginationMetadata" {
				t.Errorf("%s pagination $ref = %v, want #/components/schemas/PaginationMetadata", route.path, got)
			}
		}
	}
}
