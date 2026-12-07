// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cli

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded request bodies (#11766): the five
// CLI-support handlers strict-decode through cli/support decodeBody
// (DisallowUnknownFields, handler.go:53), the packet/render decodeBody
// (packet/render/handler.go:84), or the score strict shape check
// (handler.go:234), so every inline request schema below — top level
// and every nested type:object with a properties map — must declare
// additionalProperties:false, or the spec advertises bodies the
// handler rejects with 400 at that depth. The render packet rides a
// $ref to the InvestigationEvidencePacket component; the root
// openapi walker resolves and pins that tree, so an inline $ref node
// is skipped here. Objects declaring additionalProperties without a
// properties map are the genuinely open map interiors (capture
// envelope.data and facts Payload, bundle query.params and
// response.data, compose dossier/supply_chain, score narration) whose
// decoders accept caller keys; they carry no struct field set to pin.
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

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	requestSchema := func(t *testing.T, doc map[string]any, path string) map[string]any {
		t.Helper()
		route, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("fragment paths missing %s", path)
		}
		op := child(t, route, "post", path)
		body := child(t, op, "requestBody", path+" post")
		content := child(t, body, "content", path+" post")
		jsonBody := child(t, content, "application/json", path+" post")
		return child(t, jsonBody, "schema", path+" post")
	}

	// walk requires every inline type:object node with a properties
	// map to be closed; removing any one nested marker fails here.
	var walk func(t *testing.T, node any, where string)
	walk = func(t *testing.T, node any, where string) {
		t.Helper()
		obj, ok := node.(map[string]any)
		if !ok {
			return
		}
		if _, isRef := obj["$ref"]; isRef {
			return
		}
		props, hasProps := obj["properties"].(map[string]any)
		if hasProps && obj["type"] == "object" && obj["additionalProperties"] != false {
			t.Errorf("%s additionalProperties = %#v, want false (handler strict-decodes)", where, obj["additionalProperties"])
		}
		if hasProps {
			names := make([]string, 0, len(props))
			for name := range props {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				walk(t, props[name], where+"."+name)
			}
		}
		if items, ok := obj["items"]; ok {
			walk(t, items, where+"[]")
		}
		for _, combiner := range []string{"allOf", "oneOf", "anyOf"} {
			if branches, ok := obj[combiner].([]any); ok {
				for _, branch := range branches {
					walk(t, branch, where+"."+combiner)
				}
			}
		}
	}

	for _, tc := range []struct {
		raw, where, path string
	}{
		{Render, "Render", "/api/v0/investigation/packet/render"},
		{Compose, "Compose", "/api/v0/service/report/compose"},
		{Capture, "Capture", "/api/v0/report/bundle/capture"},
		{Validate, "Validate", "/api/v0/report/bundle/validate"},
		{Score, "Score", "/api/v0/answer-quality/score"},
	} {
		doc := fragment(t, tc.raw, tc.where)
		walk(t, requestSchema(t, doc, tc.path), "post "+tc.path+" $")
	}
}

// TestStrictValidateBundleNestedExact pins the validate request's
// bundle subtree against reportbundle.Bundle (#11766 review, PR
// #12278): every struct-shaped level names exactly the decoded
// fields, including response.error.profiles (querycontract
// ErrorEnvelope.Profiles), which an earlier fragment omitted while
// the strict decoder accepts it. Lane C12 pins the capture/compose/
// score trees exactly; this closes the validate remainder.
func TestStrictValidateBundleNestedExact(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(Validate)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Validate: fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}
	propsOf := func(t *testing.T, node map[string]any, where string) map[string]any {
		t.Helper()
		return child(t, node, "properties", where)
	}
	exact := func(t *testing.T, node map[string]any, where string, keys ...string) map[string]any {
		t.Helper()
		if node["additionalProperties"] != false {
			t.Errorf("%s additionalProperties = %#v, want false (handler strict-decodes)", where, node["additionalProperties"])
		}
		props := propsOf(t, node, where)
		want := make(map[string]bool, len(keys))
		for _, key := range keys {
			want[key] = true
			if _, ok := props[key]; !ok {
				t.Errorf("%s: missing property %q (decoded struct field)", where, key)
			}
		}
		for key := range props {
			if !want[key] {
				t.Errorf("%s: phantom property %q not accepted by the decoded struct", where, key)
			}
		}
		return props
	}

	route, ok := doc["/api/v0/report/bundle/validate"].(map[string]any)
	if !ok {
		t.Fatal("fragment paths missing /api/v0/report/bundle/validate")
	}
	op := child(t, route, "post", "validate")
	body := child(t, op, "requestBody", "validate post")
	content := child(t, body, "content", "validate post")
	schema := child(t, child(t, content, "application/json", "validate post"), "schema", "validate post")
	top := propsOf(t, schema, "validate request")
	bundleNode := child(t, top, "bundle", "validate request")

	// Owner: reportbundle.Bundle.
	bundle := exact(t, bundleNode, "validate $.bundle",
		"schema_version", "bundle_id", "created_at", "reporter_note",
		"query", "response", "evidence", "redaction", "payloads", "validation")
	// Owner: reportbundle.CapturedQuery; params stays a caller map.
	exact(t, child(t, bundle, "query", "validate $.bundle"), "validate $.bundle.query",
		"surface", "target", "method", "params", "profile")
	// Owner: reportbundle.CapturedResponse; data stays RawMessage.
	response := exact(t, child(t, bundle, "response", "validate $.bundle"), "validate $.bundle.response",
		"truth", "error", "truncated", "data", "data_digest")
	// Owner: querycontract.TruthEnvelope.
	exact(t, child(t, response, "truth", "validate $.bundle.response"), "validate $.bundle.response.truth",
		"level", "capability", "profile", "basis", "backend", "freshness",
		"reason", "truncated", "omissions")
	// Owner: querycontract.ErrorEnvelope plus ErrorProfiles.
	errProps := exact(t, child(t, response, "error", "validate $.bundle.response"), "validate $.bundle.response.error",
		"code", "message", "capability", "correlation_id", "profiles", "details")
	exact(t, child(t, errProps, "profiles", "validate $.bundle.response.error"), "validate $.bundle.response.error.profiles",
		"current", "required")
	// Owner: reportbundle.EvidenceContext.
	exact(t, child(t, bundle, "evidence", "validate $.bundle"), "validate $.bundle.evidence",
		"citations", "fact_refs", "fact_refs_state", "fact_refs_reason")
	// Owner: reportbundle.RedactionProfile.
	exact(t, child(t, bundle, "redaction", "validate $.bundle"), "validate $.bundle.redaction",
		"profile", "rules")
	// Owner: reportbundle.PayloadAttachment.
	exact(t, child(t, bundle, "payloads", "validate $.bundle"), "validate $.bundle.payloads",
		"warning", "excerpts", "facts")
	// Owner: reportbundle.Validation.
	exact(t, child(t, bundle, "validation", "validate $.bundle"), "validate $.bundle.validation",
		"status", "checks")
}
