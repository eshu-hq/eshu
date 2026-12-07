// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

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
		{InvestigationWorkflows, "InvestigationWorkflows"},
		{VisualizationPackets, "VisualizationPackets"},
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
		{"post", "/api/v0/evidence/citations"},
		{"post", "/api/v0/investigation-workflows/resolve"},
		{"post", "/api/v0/visualizations/derive"},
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
}

// TestStrictRequestNestedHandlesClosed pins the closed handles[] item
// object in the evidence-citations request body (#11766 review round 2,
// PR #12278): query/evidence decodes the body through
// querycontract.ReadJSON into a struct holding []EvidenceCitationHandle
// (querycontract/evidence/citation_handle.go), so an undeclared key
// inside a handle answers 400 and the published items object must
// declare additionalProperties:false with exactly the nine decoded
// handle fields.
func TestStrictRequestNestedHandlesClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(Routes)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	const path = "/api/v0/evidence/citations"
	node, ok := doc[path].(map[string]any)
	if !ok {
		t.Fatalf("Routes fragment missing path %s", path)
	}
	op := child(t, node, "post", path)
	body := child(t, op, "requestBody", path+" post")
	content := child(t, body, "content", path+" post")
	jsonBody := child(t, content, "application/json", path+" post")
	schema := child(t, jsonBody, "schema", path+" post")
	props := child(t, schema, "properties", path+" post")
	handles := child(t, props, "handles", path+" post")
	items := child(t, handles, "items", path+" post")
	if items["additionalProperties"] != false {
		t.Errorf("post %s handles items additionalProperties = %#v, want false (handler strict-decodes []EvidenceCitationHandle)",
			path, items["additionalProperties"])
	}
	itemProps := child(t, items, "properties", path+" post")
	for _, want := range []string{"kind", "repo_id", "relative_path", "entity_id", "evidence_family", "reason", "start_line", "end_line", "confidence"} {
		if _, ok := itemProps[want]; !ok {
			t.Errorf("post %s handles items missing property %q (EvidenceCitationHandle field)", path, want)
		}
	}
	if got, want := len(itemProps), 9; got != want {
		t.Errorf("post %s handles items property count = %d, want %d (exactly the EvidenceCitationHandle fields)", path, got, want)
	}
}
