// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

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
		{AWSRuntimeDrift, "AWSRuntimeDrift"},
		{RuntimeDrift, "RuntimeDrift"},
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
		{"post", "/api/v0/aws/runtime-drift/findings"},
		{"post", "/api/v0/cloud/runtime-drift/findings"},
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

func TestDNSRecordsOpenAPIFragment(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(DNSRecords)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("DNSRecords: fragment is not valid JSON: %v", err)
	}
	routeNode, ok := doc["/api/v0/cloud/dns-records"].(map[string]any)
	if !ok {
		t.Fatal("DNSRecords missing /api/v0/cloud/dns-records path")
	}
	op, ok := routeNode["get"].(map[string]any)
	if !ok {
		t.Fatal("DNSRecords /api/v0/cloud/dns-records missing get operation")
	}
	if op["operationId"] != "listCloudDNSRecords" {
		t.Fatalf("operationId = %#v, want listCloudDNSRecords", op["operationId"])
	}
	if op["x-scoped-token-support"] != true {
		t.Fatalf("x-scoped-token-support = %#v, want true", op["x-scoped-token-support"])
	}
	params, ok := op["parameters"].([]any)
	if !ok {
		t.Fatal("DNSRecords get operation missing parameters slice")
	}
	seen := make(map[string]bool, len(params))
	for _, rawParam := range params {
		if paramMap, ok := rawParam.(map[string]any); ok {
			if name, ok := paramMap["name"].(string); ok {
				seen[name] = true
			}
		}
	}
	for _, want := range []string{
		"provider", "account_id", "hosted_zone_id", "hosted_zone_name",
		"record_name", "record_type", "target", "owning_repo_id",
		"limit", "cursor",
	} {
		if !seen[want] {
			t.Fatalf("DNSRecords OpenAPI parameters missing %q", want)
		}
	}
}
