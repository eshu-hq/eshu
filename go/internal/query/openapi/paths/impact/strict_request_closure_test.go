// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded request bodies (#11766): every inline
// application/json request schema the handlers strict-decode through
// querycontract.ReadJSON (unknown field answers 400, trailing data answers
// 400) must declare additionalProperties:false, or the spec advertises
// bodies the handler rejects. Routes already folds the unexported
// blastRadius and deploymentConfigInfluence fragments, so resolving through
// the exported Routes, Contract, Rest, and Exposure covers every route
// closed in this change.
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

	// doc merges every exported fragment in this package, the same way
	// openapi/spec.go concatenates them into the published document.
	doc := map[string]any{}
	for _, tc := range []struct {
		raw   string
		where string
	}{
		{Routes, "Routes"},
		{Contract, "Contract"},
		{Rest, "Rest"},
		{Exposure, "Exposure"},
		{HostBlastRadius, "HostBlastRadius"},
	} {
		for path, node := range fragment(t, tc.raw, tc.where) {
			if _, dup := doc[path]; dup {
				t.Fatalf("%s: duplicate path key %q across impact fragments", tc.where, path)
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

	requestSchema := func(t *testing.T, method, path string) map[string]any {
		t.Helper()
		route, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("impact fragments missing path %s", path)
		}
		op := child(t, route, method, path)
		body := child(t, op, "requestBody", path+" "+method)
		content := child(t, body, "content", path+" "+method)
		jsonBody := child(t, content, "application/json", path+" "+method)
		return child(t, jsonBody, "schema", path+" "+method)
	}

	routes := []struct{ method, path string }{
		// Owner: impact/blast_radius.go and
		// impact/deployment_config_influence.go, folded into Routes.
		{"post", "/api/v0/impact/blast-radius"},
		{"post", "/api/v0/impact/deployment-config-influence"},
		// Owner: impact/contract.go.
		{"post", "/api/v0/impact/contracts"},
		// Owner: impact/exposure.go.
		{"post", "/api/v0/impact/trace-exposure-path"},
		// Owner: impact/host_blast_radius.go.
		{"post", "/api/v0/impact/host-blast-radius"},
		// Owner: impact/routes.go.
		{"post", "/api/v0/impact/trace-deployment-chain"},
		{"post", "/api/v0/impact/change-surface"},
		{"post", "/api/v0/impact/change-surface/investigate"},
		// Owner: impact/rest.go.
		{"post", "/api/v0/impact/pre-change"},
		{"post", "/api/v0/impact/developer-change-plan"},
		{"post", "/api/v0/impact/entity-map"},
		{"post", "/api/v0/impact/resource-investigation"},
		{"post", "/api/v0/impact/trace-resource-to-code"},
		{"post", "/api/v0/impact/explain-dependency-path"},
	}
	for _, route := range routes {
		schema := requestSchema(t, route.method, route.path)
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
}

// TestStrictRequestNestedChangesItemsClosed proves the pre-change and
// developer-change-plan changes[] item schemas are closed objects whose
// property set is exactly the decoded preChangeFileChange fields (#11766
// review round 2, PR #12278): the handlers strict-decode changes items
// through DisallowUnknownFields (impact/prechange_request.go), so an
// undeclared item key answers 400 and the published schema must not
// advertise it. Removing a nested additionalProperties:false marker fails
// this test.
func TestStrictRequestNestedChangesItemsClosed(t *testing.T) {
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

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	rest := fragment(t, Rest, "Rest")
	for _, path := range []string{"/api/v0/impact/pre-change", "/api/v0/impact/developer-change-plan"} {
		where := "post " + path
		route, ok := rest[path].(map[string]any)
		if !ok {
			t.Fatalf("Rest fragment missing path %s", path)
		}
		schema := child(t, child(t, child(t, child(t, child(t, route, "post", path), "requestBody", where), "content", where), "application/json", where), "schema", where)
		properties := child(t, schema, "properties", where)
		changes := child(t, properties, "changes", where+" changes")
		items := child(t, changes, "items", where+" changes")
		if items["additionalProperties"] != false {
			t.Errorf("%s changes items additionalProperties = %#v, want false (handler strict-decodes items)",
				where, items["additionalProperties"])
		}
		itemProps := child(t, items, "properties", where+" changes items")
		for _, want := range []string{"path", "old_path", "status"} {
			if _, ok := itemProps[want]; !ok {
				t.Errorf("%s changes items missing property %q (decoded preChangeFileChange field)", where, want)
			}
		}
		if got, want := len(itemProps), 3; got != want {
			t.Errorf("%s changes items property count = %d, want %d (exactly the decoded struct fields)", where, got, want)
		}
	}
}

func TestHostBlastRadiusOpenAPIIncludesActiveSecurityFindings(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(HostBlastRadius), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("HostBlastRadius fragment invalid JSON: %v", err)
	}
	route := doc["/api/v0/impact/host-blast-radius"].(map[string]any)
	post := route["post"].(map[string]any)
	responses := post["responses"].(map[string]any)
	okResp := responses["200"].(map[string]any)
	content := okResp["content"].(map[string]any)
	appJSON := content["application/json"].(map[string]any)
	schema := appJSON["schema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	if _, ok := props["active_security_findings"]; !ok {
		t.Fatal("host-blast-radius 200 response missing active_security_findings property")
	}
	reqList, _ := schema["required"].([]any)
	found := false
	for _, r := range reqList {
		if r == "active_security_findings" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("host-blast-radius 200 required = %v, want active_security_findings", reqList)
	}
}
