// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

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
		{Ask, "Ask"},
		{Content, "Content"},
		{Entities, "Entities"},
		{Semantic, "Semantic"},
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
		{"post", "/api/v0/ask"},
		{"post", "/api/v0/content/files/read"},
		{"post", "/api/v0/content/files/lines"},
		{"post", "/api/v0/content/entities/read"},
		{"post", "/api/v0/content/files/search"},
		{"post", "/api/v0/content/entities/search"},
		{"post", "/api/v0/content/dockerfile-installs/search"},
		{"post", "/api/v0/content/php-config/search"},
		{"post", "/api/v0/entities/resolve"},
		{"post", "/api/v0/search/semantic"},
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

// TestStrictRequestNestedCursorsClosed pins the closed cursor objects in
// this package's content-search request bodies (#11766 review round 2, PR
// #12278): the file, entity, and dockerfile-install search handlers all
// strict-decode through querycontract.ReadJSON into structs holding a
// nested cursor struct (contentread.search_request.go cursor +
// querycontract.SearchCursor; contentread/dockerfile_install_search.go
// dockerfileInstallSearchRequest), so an undeclared cursor key answers
// 400 and the published cursor must declare additionalProperties:false
// with exactly the decoded fields. The file cursor publishes only
// repo_id/relative_path: start_line/entity_id are known struct fields the
// handler refuses with 400 (fileCursorError in
// contentread/search_request.go), so any third key fails either way.
func TestStrictRequestNestedCursorsClosed(t *testing.T) {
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

	doc := fragment(t, Content, "Content")

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	cursorOf := func(t *testing.T, path string) map[string]any {
		t.Helper()
		node, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("Content fragment missing path %s", path)
		}
		op := child(t, node, "post", path)
		body := child(t, op, "requestBody", path+" post")
		content := child(t, body, "content", path+" post")
		jsonBody := child(t, content, "application/json", path+" post")
		schema := child(t, jsonBody, "schema", path+" post")
		props := child(t, schema, "properties", path+" post")
		return child(t, props, "cursor", path+" post")
	}

	for _, tc := range []struct {
		path  string
		props []string
	}{
		{"/api/v0/content/files/search", []string{"repo_id", "relative_path"}},
		{"/api/v0/content/entities/search", []string{"repo_id", "relative_path", "start_line", "entity_id"}},
		{"/api/v0/content/dockerfile-installs/search", []string{"basis", "repo_id", "relative_path", "start_line", "entity_id"}},
	} {
		cursor := cursorOf(t, tc.path)
		if cursor["additionalProperties"] != false {
			t.Errorf("post %s cursor additionalProperties = %#v, want false (handler strict-decodes the nested cursor struct)",
				tc.path, cursor["additionalProperties"])
		}
		props, ok := cursor["properties"].(map[string]any)
		if !ok {
			t.Fatalf("post %s cursor has no properties object", tc.path)
		}
		for _, want := range tc.props {
			if _, ok := props[want]; !ok {
				t.Errorf("post %s cursor missing property %q (decoded cursor struct field)", tc.path, want)
			}
		}
		if got := len(props); got != len(tc.props) {
			t.Errorf("post %s cursor property count = %d, want %d (exactly the decoded cursor struct fields)", tc.path, got, len(tc.props))
		}
	}
}

// TestContentFilesSearchFastPathRequestAndResponseSchemas pins the closed
// request and 200-response schema definitions for group_by and order on
// POST /api/v0/content/files/search (#12314).
func TestContentFilesSearchFastPathRequestAndResponseSchemas(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Content), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Content fragment is not valid JSON: %v", err)
	}

	child := func(node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}
	enumValues := func(node map[string]any, where string) []string {
		t.Helper()
		raw, ok := node["enum"].([]any)
		if !ok {
			t.Fatalf("%s: missing enum slice", where)
		}
		out := make([]string, 0, len(raw))
		for _, v := range raw {
			s, ok := v.(string)
			if !ok {
				t.Fatalf("%s: non-string enum member %#v", where, v)
			}
			out = append(out, s)
		}
		return out
	}

	route := child(doc, "/api/v0/content/files/search", "Content")
	op := child(route, "post", "/api/v0/content/files/search")
	reqBody := child(op, "requestBody", "files/search requestBody")
	reqContent := child(reqBody, "content", "files/search request content")
	reqJSON := child(reqContent, "application/json", "files/search request application/json")
	reqSchema := child(reqJSON, "schema", "files/search request schema")
	if reqSchema["additionalProperties"] != false {
		t.Fatalf("request additionalProperties = %#v, want false", reqSchema["additionalProperties"])
	}
	reqProps := child(reqSchema, "properties", "files/search request properties")

	groupByReq := child(reqProps, "group_by", "request.properties.group_by")
	if groupByReq["type"] != "string" {
		t.Errorf("request group_by type = %#v, want string", groupByReq["type"])
	}
	if got := enumValues(groupByReq, "request.properties.group_by"); len(got) != 1 || got[0] != "repo_id" {
		t.Errorf("request group_by enum = %v, want [repo_id]", got)
	}

	orderReq := child(reqProps, "order", "request.properties.order")
	if orderReq["type"] != "string" || orderReq["default"] != "ordered" {
		t.Errorf("request order type/default = (%#v, %#v), want (string, ordered)", orderReq["type"], orderReq["default"])
	}
	if got := enumValues(orderReq, "request.properties.order"); len(got) != 2 || got[0] != "ordered" || got[1] != "unordered" {
		t.Errorf("request order enum = %v, want [ordered unordered]", got)
	}

	responses := child(op, "responses", "files/search responses")
	resp200 := child(responses, "200", "files/search 200")
	respContent := child(resp200, "content", "files/search 200 content")
	respJSON := child(respContent, "application/json", "files/search 200 application/json")
	respSchema := child(respJSON, "schema", "files/search 200 schema")
	respProps := child(respSchema, "properties", "files/search 200 properties")

	groupByResp := child(respProps, "group_by", "200.properties.group_by")
	if got := enumValues(groupByResp, "200.properties.group_by"); len(got) != 1 || got[0] != "repo_id" {
		t.Errorf("200 group_by enum = %v, want [repo_id]", got)
	}
	orderResp := child(respProps, "order", "200.properties.order")
	if got := enumValues(orderResp, "200.properties.order"); len(got) != 2 || got[0] != "ordered" || got[1] != "unordered" {
		t.Errorf("200 order enum = %v, want [ordered unordered]", got)
	}
	groups := child(respProps, "groups", "200.properties.groups")
	if groups["type"] != "array" {
		t.Errorf("200 groups type = %#v, want array", groups["type"])
	}
	items := child(groups, "items", "200.properties.groups.items")
	itemProps := child(items, "properties", "200.properties.groups.items.properties")
	for _, field := range []string{"repo_id", "repo_name", "match_count"} {
		prop := child(itemProps, field, "200.groups.items."+field)
		if desc, _ := prop["description"].(string); !strings.Contains(desc, "querycontract.RepoContentMatchGroup") {
			t.Errorf("200 groups.items.%s description = %q, want owner querycontract.RepoContentMatchGroup", field, desc)
		}
	}
	child(respProps, "documents_not_searched", "200.properties.documents_not_searched")
	dnsState := child(respProps, "documents_not_searched_state", "200.properties.documents_not_searched_state")
	if got := enumValues(dnsState, "200.properties.documents_not_searched_state"); len(got) != 3 || got[0] != "exact" || got[1] != "partial" || got[2] != "unknown" {
		t.Errorf("200 documents_not_searched_state enum = %v, want [exact partial unknown]", got)
	}
}
