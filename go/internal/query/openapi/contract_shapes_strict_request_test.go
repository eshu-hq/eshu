// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for request
// bodies whose handlers strict-decode through querycontract.ReadJSON (or
// the identical apilib/local optional decoders) (#11766 review): an unknown
// field answers 400 naming the field and trailing data answers 400, so the
// request schema must declare additionalProperties:false or the spec
// advertises bodies the handler rejects. Coverage is every strict family:
// admin, auth-admin and local totp/api-token mutations, impact (including
// pre-change), compare, iac dead, and the remainder probed in review round
// 2 (ask, local-identity/setup/browser-session, aws+cloud runtime-drift,
// code/*, content/*, ecosystem/entities/evidence, iac
// management/import-plan/unmanaged, infra, investigation-workflows,
// query-playbooks, relationships, replatforming, search/semantic,
// terraform config-state-drift, visualizations) — each handler traced to
// querycontract.ReadJSON into a struct (or an identical local
// DisallowUnknownFields decoder). TestStrictRequestSchemaCompleteness
// below sweeps the whole spec so no open request schema can remain
// silently: every object request schema is closed here or allowlisted
// there with its non-strict decoder cited.
// strictRequestRoutes lists every route whose handler strict-decodes its
// request body through querycontract.ReadJSON (or an identical local
// DisallowUnknownFields decoder). TestStrictRequestSchemasClosed pins the
// closed top-level field set and TestStrictRequestNestedObjectsClosed walks
// the nested objects below; keep both in lockstep with the handlers.
var strictRequestRoutes = []struct{ method, path string }{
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
	// Remainder (review round 2): every handler below strict-decodes
	// through querycontract.ReadJSON into a struct (ask/handler.go,
	// local/handler.go+helpers.go, setup_handler.go,
	// setup_mfa_handler.go, browser_session_handler.go,
	// iac/aws_runtime_drift.go, cloud_runtime_drift.go,
	// codequery/*, language/handler.go, contentread/*, infra.go,
	// infra_graph_summary_packet.go, relationships_catalog.go,
	// entity/handler.go, evidence/citation.go,
	// investigation_workflow_handler.go, playbook/handler.go,
	// iac/management.go+import_plan.go+replatforming*.go,
	// semanticsearch/semantic_search.go, terraform/drift/handler.go,
	// visualization/handler.go — top level strict; its nested
	// source_response stays an opaque RawMessage by design).
	{"post", "/api/v0/ask"},
	{"patch", "/api/v0/auth/browser-session/context"},
	{"post", "/api/v0/auth/local/bootstrap"},
	{"post", "/api/v0/auth/local/break-glass"},
	{"post", "/api/v0/auth/local/break-glass/session"},
	{"post", "/api/v0/auth/local/invitations"},
	{"post", "/api/v0/auth/local/invitations/accept"},
	{"post", "/api/v0/auth/local/login"},
	{"post", "/api/v0/auth/local/password/rotate"},
	{"post", "/api/v0/auth/local/users/{user_id}/mfa-reset"},
	{"post", "/api/v0/auth/local/users/{user_id}/password"},
	{"post", "/api/v0/auth/setup/admin"},
	{"post", "/api/v0/auth/setup/claim"},
	{"post", "/api/v0/auth/setup/mfa"},
	{"post", "/api/v0/aws/runtime-drift/findings"},
	{"post", "/api/v0/cloud/runtime-drift/findings"},
	{"post", "/api/v0/code/bundles"},
	{"post", "/api/v0/code/call-chain"},
	{"post", "/api/v0/code/call-chain/compare"},
	{"post", "/api/v0/code/call-graph/metrics"},
	{"post", "/api/v0/code/complexity"},
	{"post", "/api/v0/code/cypher"},
	{"post", "/api/v0/code/dead-code"},
	{"post", "/api/v0/code/dead-code/cross-repo"},
	{"post", "/api/v0/code/dead-code/investigate"},
	{"post", "/api/v0/code/divergence/findings"},
	{"post", "/api/v0/code/divergence/investigate"},
	{"post", "/api/v0/code/divergence/report"},
	{"post", "/api/v0/code/flow/cfg-summary"},
	{"post", "/api/v0/code/flow/pdg-summary"},
	{"post", "/api/v0/code/flow/reaching-def"},
	{"post", "/api/v0/code/flow/taint-path"},
	{"post", "/api/v0/code/imports/investigate"},
	{"post", "/api/v0/code/language-query"},
	{"post", "/api/v0/code/quality/inspect"},
	{"post", "/api/v0/code/relationships"},
	{"post", "/api/v0/code/relationships/story"},
	{"post", "/api/v0/code/routes/callers"},
	{"post", "/api/v0/code/search"},
	{"post", "/api/v0/code/security/secrets/investigate"},
	{"post", "/api/v0/code/structure/inventory"},
	{"post", "/api/v0/code/symbols/search"},
	{"post", "/api/v0/code/topics/investigate"},
	{"post", "/api/v0/code/visualize"},
	{"post", "/api/v0/content/dockerfile-installs/search"},
	{"post", "/api/v0/content/entities/read"},
	{"post", "/api/v0/content/entities/search"},
	{"post", "/api/v0/content/files/lines"},
	{"post", "/api/v0/content/files/read"},
	{"post", "/api/v0/content/files/search"},
	{"post", "/api/v0/content/php-config/search"},
	{"post", "/api/v0/ecosystem/graph-summary"},
	{"post", "/api/v0/entities/resolve"},
	{"post", "/api/v0/evidence/citations"},
	{"post", "/api/v0/iac/management-status"},
	{"post", "/api/v0/iac/management-status/explain"},
	{"post", "/api/v0/iac/terraform-import-plan/candidates"},
	{"post", "/api/v0/iac/unmanaged-resources"},
	{"post", "/api/v0/infra/relationships"},
	{"post", "/api/v0/infra/resources/search"},
	{"post", "/api/v0/investigation-workflows/resolve"},
	{"post", "/api/v0/query-playbooks/resolve"},
	{"post", "/api/v0/relationships/edges"},
	{"post", "/api/v0/replatforming/ownership-packets"},
	{"post", "/api/v0/replatforming/plans"},
	{"post", "/api/v0/replatforming/rollups"},
	{"post", "/api/v0/search/semantic"},
	{"post", "/api/v0/terraform/config-state-drift/findings"},
	{"post", "/api/v0/visualizations/derive"},
}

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

	routes := strictRequestRoutes
	for _, route := range routes {
		schema := strictRequestSchema(t, paths, schemas, route.method, route.path)
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
}

// openRequestSchemaAllowlist names every object request schema that may
// stay open, with the non-strict decoder that proves it (file:line in the
// reason). It is empty today: every probed handler strict-decodes. An
// entry must cite a map/opaque decoder (map[string]any, json.RawMessage,
// or a decoder without DisallowUnknownFields); TestStrictRequestSchemasClosed
// pins the closed set and the sweep below fails on any open schema that
// is in neither set, and on a stale allowlist entry whose schema closed.
var openRequestSchemaAllowlist = map[string]string{}

// TestStrictRequestSchemaCompleteness sweeps every post/put/patch
// application/json request schema in the spec: an object schema (inline
// or via $ref) must declare additionalProperties:false or appear in
// openRequestSchemaAllowlist with its decoder cited — no silent remainder
// (#11766 review round 2).
func TestStrictRequestSchemaCompleteness(t *testing.T) {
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

	seenAllowlisted := map[string]bool{}
	for path, rawRoute := range paths {
		route, ok := rawRoute.(map[string]any)
		if !ok {
			continue
		}
		for _, method := range []string{"post", "put", "patch"} {
			op, ok := route[method].(map[string]any)
			if !ok {
				continue
			}
			schema, found := requestSchemaIfPresent(op, schemas)
			if !found {
				continue
			}
			if schema["type"] != "object" && schema["properties"] == nil {
				continue
			}
			key := method + " " + path
			if schema["additionalProperties"] == false {
				if _, stale := openRequestSchemaAllowlist[key]; stale {
					t.Errorf("%s is allowlisted open but its schema is closed; drop the stale entry", key)
				}
				continue
			}
			if reason, allowed := openRequestSchemaAllowlist[key]; allowed {
				if strings.TrimSpace(reason) == "" {
					t.Errorf("%s allowlist entry cites no decoder", key)
				}
				seenAllowlisted[key] = true
				continue
			}
			t.Errorf("%s request schema additionalProperties = %#v, want false or an allowlist entry citing its non-strict decoder",
				key, schema["additionalProperties"])
		}
	}
	for key := range openRequestSchemaAllowlist {
		if !seenAllowlisted[key] {
			t.Errorf("allowlist entry %q matches no open request schema; drop it or fix the key", key)
		}
	}
}

// TestStrictRequestNestedChangesItemsClosed proves the published spec's
// pre-change and developer-change-plan changes[] item schemas are closed
// objects whose property set is exactly the decoded preChangeFileChange
// fields (#11766 review round 2, PR #12278). TestStrictRequestSchemaCompleteness
// above only inspects the top-level object schema returned by
// requestSchemaIfPresent; without this test a removed nested
// additionalProperties:false marker would pass the sweep while the handler
// (impact/prechange_request.go) still rejects undeclared item keys with
// 400. Removing a nested marker fails this test.
func TestStrictRequestNestedChangesItemsClosed(t *testing.T) {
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

	for _, path := range []string{"/api/v0/impact/pre-change", "/api/v0/impact/developer-change-plan"} {
		schema := strictRequestSchema(t, paths, schemas, "post", path)
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("post %s request schema has no properties object", path)
		}
		changes, ok := properties["changes"].(map[string]any)
		if !ok {
			t.Fatalf("post %s request schema has no changes object", path)
		}
		items, ok := changes["items"].(map[string]any)
		if !ok {
			t.Fatalf("post %s changes has no items object", path)
		}
		if items["additionalProperties"] != false {
			t.Errorf("post %s changes items additionalProperties = %#v, want false (handler strict-decodes items)",
				path, items["additionalProperties"])
		}
		itemProps, ok := items["properties"].(map[string]any)
		if !ok {
			t.Fatalf("post %s changes items has no properties object", path)
		}
		for _, want := range []string{"path", "old_path", "status"} {
			if _, ok := itemProps[want]; !ok {
				t.Errorf("post %s changes items missing property %q (decoded preChangeFileChange field)", path, want)
			}
		}
		if got, want := len(itemProps), 3; got != want {
			t.Errorf("post %s changes items property count = %d, want %d (exactly the decoded struct fields)", path, got, want)
		}
	}
}

// openNestedObjectAllowlist names nested request objects (strict route
// plus the JSON path below the request schema, e.g. "post
// /api/v0/report/bundle/capture $.envelope") that may stay open because
// the handler decodes that subtree into a map[string]any or an opaque
// json.RawMessage rather than a struct, so unknown keys survive decode.
// It is empty today: every nested object with a properties map in a
// strict route's request schema decodes into a struct (3 content-search
// cursors, evidence citation handles[], impact pre-change/developer-plan
// changes[]), and DisallowUnknownFields rejects undeclared keys at every
// depth. An entry must cite the map/opaque decoder (file:line) in its
// reason; the walker fails on a blank reason and on a stale entry whose
// object closed.
var openNestedObjectAllowlist = map[string]string{}

// TestStrictRequestNestedObjectsClosed walks every strict route's request
// schema and requires each nested type:object schema with a properties
// map — a direct child or an array items object, at any depth, following
// inline schemas and nested $refs — to declare additionalProperties:false
// or appear in openNestedObjectAllowlist with its map/RawMessage decoder
// cited, so the next nested struct cannot drift open while the handler
// strict-decodes it (#11766 review round 2, PR #12278). Removing a nested
// additionalProperties:false marker fails this test. Schemas without
// type:object carry no nested-struct disposition: typeless maps such as
// evidence subject and opaque strings such as rank cursors declare no
// struct fields, and typeless combiner branches (recover-generations
// oneOf, relationship-story anyOf) only constrain the parent object.
// The sibling completeness test pins the top-level disposition.
func TestStrictRequestNestedObjectsClosed(t *testing.T) {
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

	var closed, allowlisted int
	seenAllowlisted := map[string]bool{}
	for _, route := range strictRequestRoutes {
		schema := strictRequestSchema(t, paths, schemas, route.method, route.path)
		walkStrictNested(t, schemas, route.method+" "+route.path, "$", schema, true, &closed, &allowlisted, seenAllowlisted)
	}
	for key := range openNestedObjectAllowlist {
		if !seenAllowlisted[key] {
			t.Errorf("allowlist entry %q matches no open nested request object; drop it or fix the key", key)
		}
	}
	t.Logf("nested request objects over %d strict routes: %d closed, %d allowlisted open", len(strictRequestRoutes), closed, allowlisted)
}

// walkStrictNested enforces the closed-or-allowlisted disposition on every
// object with a properties map at or below node. loc is the JSON path from
// the request schema root ($.cursor, $.handles[]); isRoot skips the
// top-level schema itself, which TestStrictRequestSchemasClosed pins.
func walkStrictNested(t *testing.T, schemas map[string]any, routeKey, loc string, node any, isRoot bool, closed, allowlisted *int, seen map[string]bool) {
	t.Helper()

	obj, ok := node.(map[string]any)
	if !ok {
		return
	}
	if ref, ok := obj["$ref"].(string); ok {
		const prefix = "#/components/schemas/"
		resolved, ok := schemas[strings.TrimPrefix(ref, prefix)].(map[string]any)
		if !ok {
			t.Errorf("%s %s: unresolved nested request schema ref %q", routeKey, loc, ref)
			return
		}
		walkStrictNested(t, schemas, routeKey, loc, resolved, isRoot, closed, allowlisted, seen)
		return
	}
	// Only a schema declaring type:object is a nested value of its own
	// that the handler decodes into a nested struct. A branch without
	// type (recover-generations oneOf, relationship-story anyOf) is a
	// required/properties constraint overlay on the parent object, not
	// a nested struct, so it carries no disposition of its own.
	props, hasProps := obj["properties"].(map[string]any)
	if hasProps && obj["type"] == "object" && !isRoot {
		key := routeKey + " " + loc
		if obj["additionalProperties"] != false {
			if reason, allowed := openNestedObjectAllowlist[key]; allowed {
				if strings.TrimSpace(reason) == "" {
					t.Errorf("%s: allowlist entry cites no decoder", key)
				}
				seen[key] = true
				*allowlisted++
				// A map/RawMessage subtree carries caller-defined
				// keys: its children declare no contract to pin.
				return
			}
			t.Errorf("%s nested object additionalProperties = %#v, want false (handler strict-decodes) or an allowlist entry citing its map/RawMessage decoder",
				key, obj["additionalProperties"])
		} else {
			*closed++
		}
	}
	if hasProps {
		names := make([]string, 0, len(props))
		for name := range props {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			walkStrictNested(t, schemas, routeKey, loc+"."+name, props[name], false, closed, allowlisted, seen)
		}
	}
	if items, ok := obj["items"]; ok {
		walkStrictNested(t, schemas, routeKey, loc+"[]", items, false, closed, allowlisted, seen)
	}
	for _, combiner := range []string{"anyOf", "oneOf", "allOf"} {
		if branches, ok := obj[combiner].([]any); ok {
			for i, branch := range branches {
				walkStrictNested(t, schemas, routeKey, loc+"."+combiner+"["+strconv.Itoa(i)+"]", branch, false, closed, allowlisted, seen)
			}
		}
	}
}

// requestSchemaIfPresent returns the operation's JSON request schema
// (resolving a top-level $ref), or found=false when the operation has no
// JSON request body.
func requestSchemaIfPresent(op, schemas map[string]any) (map[string]any, bool) {
	body, ok := op["requestBody"].(map[string]any)
	if !ok {
		return nil, false
	}
	content, ok := body["content"].(map[string]any)
	if !ok {
		return nil, false
	}
	jsonBody, ok := content["application/json"].(map[string]any)
	if !ok {
		return nil, false
	}
	schema, ok := jsonBody["schema"].(map[string]any)
	if !ok {
		return nil, false
	}
	if ref, ok := schema["$ref"].(string); ok {
		resolved, ok := schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any)
		return resolved, ok
	}
	return schema, true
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
