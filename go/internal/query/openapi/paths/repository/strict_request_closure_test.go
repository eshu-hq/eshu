// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded runtime-declarations query (#11766): the
// handler decodes through listRequest with DisallowUnknownFields
// (query/runtime/declaration/request.go:83), so the request schema
// must declare additionalProperties:false with exactly the seven
// decoded listRequest fields (cursor is an opaque string; the route
// carries no nested request objects).
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(RuntimeDeclarations)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("RuntimeDeclarations: fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	const path = "/api/v0/runtime-declarations/query"
	route, ok := doc[path].(map[string]any)
	if !ok {
		t.Fatalf("fragment paths missing %s", path)
	}
	op := child(t, route, "post", path)
	body := child(t, op, "requestBody", path+" post")
	content := child(t, body, "content", path+" post")
	schema := child(t, child(t, content, "application/json", path+" post"), "schema", path+" post")

	if schema["additionalProperties"] != false {
		t.Errorf("post %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
			path, schema["additionalProperties"])
	}
	props := child(t, schema, "properties", path+" post")
	// Owner: declaration listRequest (request.go).
	want := map[string]bool{
		"runtime": true, "version_below": true, "major_below": true,
		"source_kind": true, "repo_ids": true, "limit": true, "cursor": true,
	}
	for key := range want {
		if _, ok := props[key]; !ok {
			t.Errorf("post %s request schema missing property %q (listRequest field)", path, key)
		}
	}
	for key := range props {
		if !want[key] {
			t.Errorf("post %s request schema phantom property %q not accepted by listRequest", path, key)
		}
	}
}
