// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestOpenAPISpecIncludesReplatformingSelectors(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	path := testutil.MustMapField(t, paths, "/api/v0/replatforming/selectors")
	get := testutil.MustMapField(t, path, "get")
	if got, want := get["operationId"], "listReplatformingSelectors"; got != want {
		t.Fatalf("operationId = %q, want %q", got, want)
	}
	if got, want := get["x-scoped-token-support"], true; got != want {
		t.Fatalf("x-scoped-token-support = %#v, want %#v", got, want)
	}
	parameters, ok := get["parameters"].([]any)
	if !ok || len(parameters) != 2 {
		t.Fatalf("parameters = %#v, want bounded limit and offset parameters", get["parameters"])
	}
	for _, name := range []string{"limit", "offset"} {
		if !openAPIParametersIncludeName(parameters, name) {
			t.Fatalf("parameters missing %q: %#v", name, parameters)
		}
	}
	responses := testutil.MustMapField(t, get, "responses")
	okResponse := testutil.MustMapField(t, responses, "200")
	content := testutil.MustMapField(t, okResponse, "content")
	jsonContent := testutil.MustMapField(t, content, "application/json")
	schema := testutil.MustMapField(t, jsonContent, "schema")
	properties := testutil.MustMapField(t, schema, "properties")
	for _, field := range []string{
		"scopes",
		"count",
		"limit",
		"offset",
		"next_offset",
		"pagination",
		"empty_scope_count",
		"supported_scope_kinds",
		"finding_kinds",
		"page_sizes",
		"readiness",
		"truncated",
	} {
		if _, ok := properties[field]; !ok {
			t.Fatalf("replatforming selectors response schema missing %s", field)
		}
	}
}
