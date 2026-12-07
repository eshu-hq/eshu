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

// TestStrictRequestSchemasClosed pins the closed field set for every
// derived strict request body (#11766 review): the schema must
// declare additionalProperties:false or the spec advertises bodies
// the handler rejects. TestStrictRequestSchemaCompleteness below
// sweeps the whole spec so no open request schema can remain
// silently, and TestStrictRequestNestedObjectsClosed walks the
// nested objects of the same derived strict set.
//
// The strict-request tests derive their route set from Spec() (#11766
// review, PR #12278): every post/put/patch application/json request
// schema in the published document is classified strict by default —
// its handler strict-decodes through querycontract.ReadJSON or an
// identical local DisallowUnknownFields decoder, so an unknown field
// answers 400 naming the field and trailing data answers 400 — and
// only a route whose traced handler does NOT strict-decode may appear
// in nonStrictRequestRouteAllowlist, citing that decoder (or the
// absence of one) by file:line. The earlier hand-list missed eight
// strict-decoded routes the spec publishes; deriving the set makes a
// silent omission impossible. The eight, with their decoders:
//   - POST /api/v0/investigation/packet/render —
//     cli/support/packet/render/handler.go:84 decodeBody
//   - POST /api/v0/service/report/compose, /api/v0/report/bundle/capture,
//     /api/v0/report/bundle/validate — cli/support/handler.go:53 decodeBody
//   - POST /api/v0/answer-quality/score — cli/support/handler.go:234
//     strict DisallowUnknownFields shape check over answerquality.Evidence
//   - POST /api/v0/runtime-declarations/query —
//     query/runtime/declaration/request.go:83 DisallowUnknownFields
//   - POST /api/v0/supply-chain/impact/suppressions —
//     query/supply/chain/suppression_mutation.go:153
//     DisallowUnknownFields
//   - POST /api/v0/relationships/catalog — allowlisted below: the
//     handler decodes no body at all.

// nonStrictRequestRouteAllowlist names every derived write route whose
// handler does NOT strict-decode its request body, with the traced
// proof (file:line). It is the ONLY explicit route list in the strict
// tests: a route absent from it is strict. An entry must cite a
// decoder without DisallowUnknownFields, a map/RawMessage decoder, or
// a handler that never reads the body; the tests below fail on a
// blank reason and on a stale entry matching no derived route.
var nonStrictRequestRouteAllowlist = map[string]string{
	"post /api/v0/relationships/catalog": "getRelationshipsCatalog (go/internal/query/relationships_catalog.go:91) never reads r.Body and mounts no decoder; the ReadJSON at relationships_catalog.go:305 belongs to the sibling /relationships/edges handler, so no field ever answers 400 on this route",
}

// derivedWriteRoute is one post/put/patch application/json request
// schema derived from Spec(), with its top-level $ref resolved.
type derivedWriteRoute struct {
	method, path string
	schema       map[string]any
}

// key returns the allowlist key for the route.
func (r derivedWriteRoute) key() string { return r.method + " " + r.path }

// derivedWriteRoutes enumerates every write-route request schema in
// the spec, sorted by path then method so failures read in a stable
// order. TestStrictRequestRouteCensus pins the derived count so a
// route cannot leave (or silently enter) the published write surface
// without a conscious reclassification here.
func derivedWriteRoutes(paths, schemas map[string]any) []derivedWriteRoute {
	var routes []derivedWriteRoute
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
			routes = append(routes, derivedWriteRoute{method: method, path: path, schema: schema})
		}
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].path != routes[j].path {
			return routes[i].path < routes[j].path
		}
		return routes[i].method < routes[j].method
	})
	return routes
}

// strictDerivedRoutes partitions the derived write routes into the
// strict set and the allowlisted non-strict set, failing on a blank
// allowlist reason or a stale allowlist key.
func strictDerivedRoutes(t *testing.T, paths, schemas map[string]any) (strict, allowlisted []derivedWriteRoute) {
	t.Helper()

	seenAllowlisted := map[string]bool{}
	for _, route := range derivedWriteRoutes(paths, schemas) {
		if reason, allowed := nonStrictRequestRouteAllowlist[route.key()]; allowed {
			if strings.TrimSpace(reason) == "" {
				t.Errorf("%s non-strict allowlist entry cites no decoder", route.key())
			}
			seenAllowlisted[route.key()] = true
			allowlisted = append(allowlisted, route)
			continue
		}
		strict = append(strict, route)
	}
	for key := range nonStrictRequestRouteAllowlist {
		if !seenAllowlisted[key] {
			t.Errorf("non-strict allowlist entry %q matches no derived write route; drop it or fix the key", key)
		}
	}
	return strict, allowlisted
}

// loadSpecPaths unmarshals Spec() and returns its paths and
// component schemas.
func loadSpecPaths(t *testing.T) (paths, schemas map[string]any) {
	t.Helper()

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
	schemas, ok = components["schemas"].(map[string]any)
	if !ok {
		t.Fatal("spec components has no schemas object")
	}
	return paths, schemas
}

// TestStrictRequestRouteCensus pins the derived write-route census:
// 123 post/put/patch application/json request schemas at #11766
// close-out, 122 strict-decoded and 1 allowlisted non-strict
// (relationships/catalog). A new or removed write route must update
// this pin and, when its handler does not strict-decode, the
// allowlist with its decoder cited.
func TestStrictRequestRouteCensus(t *testing.T) {
	t.Parallel()

	paths, schemas := loadSpecPaths(t)
	strict, allowlisted := strictDerivedRoutes(t, paths, schemas)
	if got, want := len(strict)+len(allowlisted), 123; got != want {
		t.Errorf("derived write routes = %d, want %d (update the census consciously)", got, want)
	}
	if got, want := len(allowlisted), 1; got != want {
		t.Errorf("allowlisted non-strict write routes = %d, want %d", got, want)
	}
	t.Logf("derived write routes: %d strict, %d allowlisted non-strict", len(strict), len(allowlisted))
}

func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	paths, schemas := loadSpecPaths(t)
	strict, _ := strictDerivedRoutes(t, paths, schemas)
	for _, route := range strict {
		if route.schema["type"] != "object" && route.schema["properties"] == nil {
			continue
		}
		if route.schema["additionalProperties"] != false {
			t.Errorf("%s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.key(), route.schema["additionalProperties"])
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
// derived strict route's request schema decodes into a struct at that
// level, and DisallowUnknownFields rejects undeclared keys at every
// depth. Genuinely open interiors declare no properties map of their
// own (capture envelope.data and facts Payload maps, bundle
// query.params and response.data, compose dossier/supply_chain maps,
// packet identity.subject and missing-hop next_check maps), so the
// walker never reaches them as struct-shaped objects. An entry must
// cite the map/opaque decoder (file:line) in its reason; the walker
// fails on a blank reason and on a stale entry whose object closed.
var openNestedObjectAllowlist = map[string]string{}

// TestStrictRequestNestedObjectsClosed walks every derived strict
// route's request schema and requires each nested type:object schema with a properties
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

	paths, schemas := loadSpecPaths(t)
	strict, _ := strictDerivedRoutes(t, paths, schemas)

	var closed, allowlisted int
	seenAllowlisted := map[string]bool{}
	for _, route := range strict {
		walkStrictNested(t, schemas, route.key(), "$", route.schema, true, &closed, &allowlisted, seenAllowlisted)
	}
	for key := range openNestedObjectAllowlist {
		if !seenAllowlisted[key] {
			t.Errorf("allowlist entry %q matches no open nested request object; drop it or fix the key", key)
		}
	}
	t.Logf("nested request objects over %d derived strict routes: %d closed, %d allowlisted open", len(strict), closed, allowlisted)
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
