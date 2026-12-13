// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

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
// bodies the handler rejects. $ref request schemas (provider-config
// create/update, api-token create, sign-in-policy update) close in the
// parent openapi components package and are covered there, not here.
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

	// doc merges every fragment in this package that carries a
	// strict-decoded inline request body, the same way openapi/spec.go
	// concatenates them into the published document.
	doc := map[string]any{}
	for _, tc := range []struct {
		raw   string
		where string
	}{
		{Routes, "Routes"},
		{Setup, "Setup"},
		{AdminMutations, "AdminMutations"},
		{AdminReads, "AdminReads"},
		{AdminProviderConfigs, "AdminProviderConfigs"},
		{Tokens, "Tokens"},
		{TOTP, "TOTP"},
	} {
		for path, node := range fragment(t, tc.raw, tc.where) {
			if _, dup := doc[path]; dup {
				t.Fatalf("%s: duplicate path key %q across auth fragments", tc.where, path)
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
			t.Fatalf("auth fragments missing path %s", path)
		}
		op := child(t, route, method, path)
		body := child(t, op, "requestBody", path+" "+method)
		content := child(t, body, "content", path+" "+method)
		jsonBody := child(t, content, "application/json", path+" "+method)
		schema := child(t, jsonBody, "schema", path+" "+method)
		if ref, ok := schema["$ref"].(string); ok {
			t.Fatalf("%s %s: request schema is $ref %q, want the inline closed object", method, path, ref)
		}
		return schema
	}

	routes := []struct{ method, path string }{
		// Owner: query/admin identity reads and mutations.
		{"post", "/api/v0/auth/admin/role-assignments"},
		{"post", "/api/v0/auth/admin/role-assignments/revoke"},
		{"post", "/api/v0/auth/admin/idp-group-mappings"},
		// Owner: query/admin/provider/config revert.
		{"post", "/api/v0/auth/admin/provider-configs/{provider_config_id}/revert"},
		// Owner: query/local api-tokens and totp mutations.
		{"post", "/api/v0/auth/local/api-tokens/{token_id}/revoke"},
		{"post", "/api/v0/auth/local/api-tokens/{token_id}/rotate"},
		{"post", "/api/v0/auth/local/mfa/totp/begin"},
		{"post", "/api/v0/auth/local/mfa/totp/confirm"},
		// Owner: query/local identity handlers, query setup handlers, and
		// the browser-session context switch (all ReadJSON). The $ref
		// local-identity bodies close in the parent components package.
		{"patch", "/api/v0/auth/browser-session/context"},
		{"post", "/api/v0/auth/local/break-glass/session"},
		{"post", "/api/v0/auth/local/users/{user_id}/mfa-reset"},
		{"post", "/api/v0/auth/local/users/{user_id}/password"},
		{"post", "/api/v0/auth/setup/admin"},
		{"post", "/api/v0/auth/setup/claim"},
		{"post", "/api/v0/auth/setup/complete"},
		{"post", "/api/v0/auth/setup/mfa"},
	}
	for _, route := range routes {
		schema := requestSchema(t, route.method, route.path)
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
}

func TestAuthProvidersRouteSchemaIncludesOktaIconHint(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes fragment is not valid JSON: %v", err)
	}
	route := doc["/api/v0/auth/providers"].(map[string]any)
	getOp := route["get"].(map[string]any)
	params := getOp["parameters"].([]any)
	foundOptionalTenant := false
	for _, rawParam := range params {
		param := rawParam.(map[string]any)
		if param["name"] == "tenant_id" && param["required"] == false {
			foundOptionalTenant = true
		}
	}
	if !foundOptionalTenant {
		t.Fatal("/api/v0/auth/providers must keep tenant_id as an optional query parameter")
	}
	schema := getOp["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	props := schema["properties"].(map[string]any)["providers"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	iconEnum := props["icon_hint"].(map[string]any)["enum"].([]any)
	hasOkta := false
	for _, val := range iconEnum {
		if val == "okta" {
			hasOkta = true
		}
	}
	if !hasOkta {
		t.Fatalf("icon_hint enum = %#v, want okta included", iconEnum)
	}
}
