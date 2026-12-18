// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestContentSourcePartialRequestFields pins the #12975 request fields on
// the content search routes: file search exposes include_lockfiles,
// language, and path_prefix, and entity search exposes budget_ms, order,
// and include_lockfiles, so the published spec cannot drift from the
// strict-decoded handler fields.
func TestContentSourcePartialRequestFields(t *testing.T) {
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
	props := func(path string) map[string]any {
		t.Helper()
		node, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("Content missing path %s", path)
		}
		schema := child(child(child(child(node, "post", path), "requestBody", path), "content", path), "application/json", path)
		return child(child(schema, "schema", path), "properties", path)
	}

	fileProps := props("/api/v0/content/files/search")
	for _, field := range []string{"include_lockfiles", "language", "path_prefix"} {
		if _, ok := fileProps[field]; !ok {
			t.Errorf("file search properties missing %q", field)
		}
	}
	if got := child(fileProps, "include_lockfiles", "file search")["type"]; got != "boolean" {
		t.Errorf("file include_lockfiles type = %v, want boolean", got)
	}

	entityProps := props("/api/v0/content/entities/search")
	for _, field := range []string{"budget_ms", "order", "include_lockfiles"} {
		if _, ok := entityProps[field]; !ok {
			t.Errorf("entity search properties missing %q", field)
		}
	}
	if got := child(entityProps, "budget_ms", "entity search")["type"]; got != "integer" {
		t.Errorf("entity budget_ms type = %v, want integer", got)
	}
}
