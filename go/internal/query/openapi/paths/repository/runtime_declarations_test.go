// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestRuntimeDeclarationsResponseDeclaresEOLRisk pins the eol_risk object schema
// on POST /api/v0/runtime-declarations/query declaration rows (#12310) so it
// stays optional and matches every JSON property emitted by packet.EOLRisk.
func TestRuntimeDeclarationsResponseDeclaresEOLRisk(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(RuntimeDeclarations)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("RuntimeDeclarations: fragment is not valid JSON: %v", err)
	}

	child := func(node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	const path = "/api/v0/runtime-declarations/query"
	route := child(doc, path, "fragment")
	post := child(route, "post", path)
	responses := child(post, "responses", path+" post")
	okResp := child(responses, "200", path+" 200")
	content := child(okResp, "content", path+" 200")
	respSchema := child(child(content, "application/json", path+" 200"), "schema", path+" 200")
	respProps := child(respSchema, "properties", path+" 200")
	declarations := child(respProps, "declarations", path+" 200")
	items := child(declarations, "items", path+" declarations")

	if required, ok := items["required"].([]any); ok {
		for _, entry := range required {
			if entry == "eol_risk" {
				t.Fatalf("declaration items.required must not require optional field eol_risk")
			}
		}
	}

	itemProps := child(items, "properties", path+" declarations.items")
	eolRisk := child(itemProps, "eol_risk", path+" declarations.items.properties")
	if got := eolRisk["type"]; got != "object" {
		t.Fatalf("eol_risk.type = %#v, want %q", got, "object")
	}
	if desc, _ := eolRisk["description"].(string); strings.TrimSpace(desc) == "" {
		t.Fatalf("eol_risk.description must be non-empty")
	}

	eolProps := child(eolRisk, "properties", path+" eol_risk")
	wantTypes := map[string]string{
		"status":             "string",
		"cycle":              "string",
		"eol_date":           "string",
		"support_date":       "string",
		"maintenance_status": "string",
		"product":            "string",
		"vendor":             "string",
		"reason":             "string",
		"snapshot_date":      "string",
		"snapshot_age_days":  "integer",
		"stale":              "boolean",
	}
	for field, wantType := range wantTypes {
		prop := child(eolProps, field, "eol_risk.properties")
		if gotType := prop["type"]; gotType != wantType {
			t.Errorf("eol_risk.properties.%s.type = %#v, want %q", field, gotType, wantType)
		}
	}
	for field := range eolProps {
		if _, ok := wantTypes[field]; !ok {
			t.Errorf("eol_risk.properties has unexpected property %q", field)
		}
	}

	statusProp := child(eolProps, "status", "eol_risk.properties")
	gotEnum, ok := statusProp["enum"].([]any)
	if !ok {
		t.Fatalf("eol_risk.properties.status.enum = %#v, want array", statusProp["enum"])
	}
	wantEnum := []any{"supported", "eol", "support-ending", "unknown"}
	if !reflect.DeepEqual(gotEnum, wantEnum) {
		t.Fatalf("eol_risk.properties.status.enum = %#v, want %#v", gotEnum, wantEnum)
	}
}
