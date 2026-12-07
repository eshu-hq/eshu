// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for request
// bodies whose handlers strict-decode through querycontract.ReadJSON (or
// the identical apilib/local optional decoders) (#11766 review): an unknown
// field answers 400 naming the field and trailing data answers 400, so the
// request schema must declare additionalProperties:false or the spec
// advertises bodies the handler rejects. Coverage is the enumerated strict
// families — admin, auth-admin and local totp/api-token mutations, impact
// (including pre-change), compare, and iac dead. Other strict-by-ReadJSON
// families outside this list are tracked by the probe in the PR report and
// are intentionally not asserted here yet.
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(Spec()), &spec); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	paths, ok := spec["paths"].(map[string]any)
	if !ok {
		t.Fatal("spec has no paths object")
	}
	components, ok := spec["components"].(map[string]any)
	if !ok {
		t.Fatal("spec has no components object")
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		t.Fatal("spec components has no schemas object")
	}

	routes := []struct{ method, path string }{
		// Owner: query/admin (handler.go, facts.go, replay.go, reopen.go,
		// generations.go, deadletters.go, inputinvalid.go,
		// changedsincepoisonedlinks.go, retire_unclaimed.go, reindex.go),
		// admin/acknowledgement, admin/retirement, and the apilib admin
		// proof reads behind the collector-failure queries.
		{"post", "/api/v0/admin/backfill"},
		{"post", "/api/v0/admin/changed-since/poisoned-links/query"},
		{"post", "/api/v0/admin/collector-failures/acknowledge"},
		{"post", "/api/v0/admin/collector-failures/acknowledgements/query"},
		{"post", "/api/v0/admin/collector-failures/query"},
		{"post", "/api/v0/admin/dead-letter"},
		{"post", "/api/v0/admin/dead-letters/query"},
		{"post", "/api/v0/admin/decisions/query"},
		{"post", "/api/v0/admin/input-invalid-facts/query"},
		{"post", "/api/v0/admin/recover-generations"},
		{"post", "/api/v0/admin/refinalize"},
		{"post", "/api/v0/admin/reindex"},
		{"post", "/api/v0/admin/reopen"},
		{"post", "/api/v0/admin/replay"},
		{"post", "/api/v0/admin/replay-events/query"},
		{"post", "/api/v0/admin/repository-retirements"},
		{"post", "/api/v0/admin/skip"},
		{"post", "/api/v0/admin/work-items/query"},
		{"post", "/api/v0/admin/workflow-retire-unclaimed"},
		// Owner: query/admin/identity, query/admin/provider/config, and
		// query sign-in-policy mutations.
		{"post", "/api/v0/auth/admin/idp-group-mappings"},
		{"post", "/api/v0/auth/admin/provider-configs"},
		{"post", "/api/v0/auth/admin/provider-configs/{provider_config_id}"},
		{"post", "/api/v0/auth/admin/provider-configs/{provider_config_id}/revert"},
		{"post", "/api/v0/auth/admin/role-assignments"},
		{"post", "/api/v0/auth/admin/role-assignments/revoke"},
		{"patch", "/api/v0/auth/admin/sign-in-policy"},
		// Owner: query/local (api_tokens.go, totp.go).
		{"post", "/api/v0/auth/local/api-tokens"},
		{"post", "/api/v0/auth/local/api-tokens/{token_id}/revoke"},
		{"post", "/api/v0/auth/local/api-tokens/{token_id}/rotate"},
		{"post", "/api/v0/auth/local/mfa/totp/begin"},
		{"post", "/api/v0/auth/local/mfa/totp/confirm"},
		// Owner: query/impact.
		{"post", "/api/v0/impact/blast-radius"},
		{"post", "/api/v0/impact/change-surface"},
		{"post", "/api/v0/impact/change-surface/investigate"},
		{"post", "/api/v0/impact/contracts"},
		{"post", "/api/v0/impact/deployment-config-influence"},
		{"post", "/api/v0/impact/developer-change-plan"},
		{"post", "/api/v0/impact/entity-map"},
		{"post", "/api/v0/impact/explain-dependency-path"},
		{"post", "/api/v0/impact/pre-change"},
		{"post", "/api/v0/impact/resource-investigation"},
		{"post", "/api/v0/impact/trace-deployment-chain"},
		{"post", "/api/v0/impact/trace-exposure-path"},
		{"post", "/api/v0/impact/trace-resource-to-code"},
		// Owner: query/compare and query/iac (dead_bounds.go).
		{"post", "/api/v0/compare/environments"},
		{"post", "/api/v0/iac/dead"},
	}
	for _, route := range routes {
		schema := strictRequestSchema(t, paths, schemas, route.method, route.path)
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
}

// strictRequestSchema returns the JSON request schema for one operation,
// resolving a top-level $ref into components/schemas.
func strictRequestSchema(t *testing.T, paths, schemas map[string]any, method, path string) map[string]any {
	t.Helper()
	route, ok := paths[path].(map[string]any)
	if !ok {
		t.Fatalf("spec paths missing %s", path)
	}
	op := lane4Child(t, route, method, path)
	body := lane4Child(t, op, "requestBody", path+" "+method)
	content := lane4Child(t, body, "content", path+" "+method)
	jsonBody := lane4Child(t, content, "application/json", path+" "+method)
	schema := lane4Child(t, jsonBody, "schema", path+" "+method)
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		resolved, ok := schemas[name].(map[string]any)
		if !ok {
			t.Fatalf("%s %s: unresolved request schema ref %q", method, path, ref)
		}
		return resolved
	}
	return schema
}
