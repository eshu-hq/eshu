// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestOpenAPISpecIncludesKubernetesCorrelations(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}

	paths := testutil.MustMapField(t, spec, "paths")
	path := testutil.MustMapField(t, paths, "/api/v0/kubernetes/correlations")
	get := testutil.MustMapField(t, path, "get")
	if got, want := get["operationId"], "listKubernetesCorrelations"; got != want {
		t.Fatalf("operationId = %#v, want %#v", got, want)
	}
	responses := testutil.MustMapField(t, get, "responses")
	okResponse := testutil.MustMapField(t, responses, "200")
	content := testutil.MustMapField(t, testutil.MustMapField(t, okResponse, "content"), "application/json")
	schema := testutil.MustMapField(t, content, "schema")
	properties := testutil.MustMapField(t, schema, "properties")
	correlations := testutil.MustMapField(t, properties, "correlations")
	items := testutil.MustMapField(t, correlations, "items")
	itemProperties := testutil.MustMapField(t, items, "properties")
	if got, want := testutil.MustMapField(t, itemProperties, "provenance_only")["type"], "boolean"; got != want {
		t.Fatalf("provenance_only type = %#v, want %#v", got, want)
	}
	if got, want := testutil.MustMapField(t, itemProperties, "outcome")["type"], "string"; got != want {
		t.Fatalf("outcome type = %#v, want %#v", got, want)
	}
}

func TestOpenAPISpecIncludesKubernetesLiveRoutes(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	for path, want := range map[string]struct {
		operationID string
		required    []string
	}{
		"/api/v0/kubernetes/resources":            {operationID: "listKubernetesResources", required: []string{"resources", "count", "limit", "truncated", "pagination"}},
		"/api/v0/kubernetes/resources/summary":    {operationID: "countKubernetesResources", required: []string{"group_by", "buckets", "count", "total_buckets", "total_objects", "limit", "offset", "truncated", "pagination"}},
		"/api/v0/kubernetes/topology/{object_id}": {operationID: "getKubernetesTopology", required: []string{"anchor", "graph_label", "sections", "section_limit", "offset", "truncated", "pagination"}},
	} {
		get := testutil.MustMapField(t, testutil.MustMapField(t, paths, path), "get")
		if got := get["operationId"]; got != want.operationID {
			t.Fatalf("%s operationId = %#v, want %q", path, got, want.operationID)
		}
		if got := get["x-scoped-token-support"]; got != true {
			t.Fatalf("%s x-scoped-token-support = %#v, want true", path, got)
		}
		ok := testutil.MustMapField(t, testutil.MustMapField(t, get, "responses"), "200")
		schema := testutil.MustMapField(t, testutil.MustMapField(t, testutil.MustMapField(t, ok, "content"), "application/json"), "schema")
		required, _ := schema["required"].([]any)
		if len(required) != len(want.required) {
			t.Fatalf("%s required = %#v, want %v", path, required, want.required)
		}
		for i, field := range want.required {
			if required[i] != field {
				t.Fatalf("%s required[%d] = %#v, want %q", path, i, required[i], field)
			}
		}
	}
}
