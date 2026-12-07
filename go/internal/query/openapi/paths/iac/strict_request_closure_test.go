// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded request body (#11766): POST
// /api/v0/iac/dead strict-decodes through querycontract.ReadJSON (unknown
// field answers 400, trailing data answers 400), so its inline
// application/json request schema must declare
// additionalProperties:false, or the spec advertises bodies the handler
// rejects.
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(Routes)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	const path = "/api/v0/iac/dead"
	route, ok := doc[path].(map[string]any)
	if !ok {
		t.Fatalf("Routes fragment missing path %s", path)
	}
	op := child(t, route, "post", path)
	body := child(t, op, "requestBody", path+" post")
	content := child(t, body, "content", path+" post")
	jsonBody := child(t, content, "application/json", path+" post")
	schema := child(t, jsonBody, "schema", path+" post")
	if schema["additionalProperties"] != false {
		t.Errorf("post %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
			path, schema["additionalProperties"])
	}
}
