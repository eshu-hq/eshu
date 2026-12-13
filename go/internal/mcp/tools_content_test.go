// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"reflect"
	"strings"
	"testing"
)

func TestContentToolsAreRegistered(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"get_file_content", "get_file_lines", "get_entity_content", "build_evidence_citation_packet", "search_file_content", "search_entity_content"} {
		tool := requireToolDefinition(t, name)
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("tool %s InputSchema type = %T, want map[string]any", name, tool.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s properties type = %T, want map[string]any", name, schema["properties"])
		}
		if name == "get_file_content" || name == "get_file_lines" {
			if _, ok := properties["repo_id"]; !ok {
				t.Fatalf("tool %s properties missing repo_id", name)
			}
		}
	}
}

func TestContentSearchSchemasDeclareQueryAndRepoID(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"search_file_content", "search_entity_content"} {
		tool := requireToolDefinition(t, name)
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("tool %s InputSchema type = %T, want map[string]any", name, tool.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s properties type = %T, want map[string]any", name, schema["properties"])
		}
		for _, field := range []string{"query", "repo_id"} {
			prop, ok := properties[field].(map[string]any)
			if !ok {
				t.Fatalf("tool %s schema missing optional %q property", name, field)
			}
			if got, want := prop["type"], "string"; got != want {
				t.Fatalf("tool %s.%s type = %#v, want %q", name, field, got, want)
			}
			desc, _ := prop["description"].(string)
			if desc == "" {
				t.Fatalf("tool %s.%s description is empty", name, field)
			}
			if field == "query" && (!strings.Contains(strings.ToLower(desc), "deprecated") || !strings.Contains(desc, "pattern must still be supplied")) {
				t.Fatalf("tool %s.query description = %q, want deprecated override noting pattern must still be supplied", name, desc)
			}
		}
		if got, want := schema["required"], []string{"pattern"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("tool %s required = %#v, want %#v", name, got, want)
		}
		if _, hasAnyOf := schema["anyOf"]; hasAnyOf {
			t.Fatalf("tool %s schema must not declare anyOf", name)
		}
		_, hasRankCursor := properties["rank_cursor"]
		if name == "search_file_content" && hasRankCursor {
			t.Fatalf("search_file_content must not declare rank_cursor")
		}
		if name == "search_entity_content" && !hasRankCursor {
			t.Fatalf("search_entity_content must keep rank_cursor")
		}
	}
}

func TestResolveRouteMapsGetFileContent(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("get_file_content", map[string]any{
		"repo_id":       "repo-1",
		"relative_path": "src/main.go",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "POST"; got != want {
		t.Fatalf("route.Method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/content/files/read"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	body, _ := route.Body.(map[string]any)
	if got, want := body["repo_id"], "repo-1"; got != want {
		t.Fatalf("body[repo_id] = %#v, want %#v", got, want)
	}
}

func TestResolveRouteMapsSearchFileContent(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("search_file_content", map[string]any{
		"pattern":  "logging",
		"repo_ids": []any{"repo-1"},
		"limit":    float64(20),
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "POST"; got != want {
		t.Fatalf("route.Method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/content/files/search"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
}

func TestResolveRouteMapsBuildEvidenceCitationPacket(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("build_evidence_citation_packet", map[string]any{
		"subject":  map[string]any{"kind": "repo"},
		"question": "what is the auth flow?",
		"handles":  []any{map[string]any{"kind": "file", "repo_id": "repo-1", "relative_path": "auth.go"}},
		"limit":    float64(5),
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "POST"; got != want {
		t.Fatalf("route.Method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/evidence/citations"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
}

// TestGetFileLinesSchemaClosed proves get_file_lines no longer advertises
// additionalProperties:true: its dispatcher forwards args unchanged to
// POST /api/v0/content/files/lines, which strict-decodes through
// querycontract.ReadJSON, so an undeclared key answers 400 (#11766).
func TestGetFileLinesSchemaClosed(t *testing.T) {
	t.Parallel()

	tool := requireToolDefinition(t, "get_file_lines")
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("get_file_lines schema type = %T, want map[string]any", tool.InputSchema)
	}
	if got := schema["additionalProperties"]; got != false {
		t.Fatalf("get_file_lines additionalProperties = %#v, want false (closed object)", got)
	}
}

func TestContentToolDescriptionsDocumentBounds(t *testing.T) {
	t.Parallel()

	fileLines := requireToolDefinition(t, "get_file_lines")
	if !strings.Contains(fileLines.Description, "500") || !strings.Contains(fileLines.Description, "next_start_line") {
		t.Fatalf("get_file_lines description = %q, want 500-line cap and next_start_line disclosure", fileLines.Description)
	}
	entityContent := requireToolDefinition(t, "get_entity_content")
	if !strings.Contains(entityContent.Description, "65,536") || !strings.Contains(entityContent.Description, "source_truncated") {
		t.Fatalf("get_entity_content description = %q, want 64 KiB cap and source_truncated disclosure", entityContent.Description)
	}
}

// TestContentSearchCursorSchemasClosed pins the closed cursor objects in
// the content-search tool schemas (#11766 review round 2, PR #12278):
// the dispatcher forwards args unchanged to the content-search HTTP
// routes, which strict-decode the nested cursor structs through
// querycontract.ReadJSON (an undeclared cursor key answers 400), so each
// published cursor must declare additionalProperties:false with exactly
// the decoded fields. Adding the marker changes no tool name or position.
func TestContentSearchCursorSchemasClosed(t *testing.T) {
	t.Parallel()

	cursorOf := func(t *testing.T, name string) map[string]any {
		t.Helper()
		tool := requireToolDefinition(t, name)
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("tool %s InputSchema type = %T, want map[string]any", name, tool.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s properties type = %T, want map[string]any", name, schema["properties"])
		}
		raw, ok := properties["cursor"]
		if !ok {
			t.Fatalf("tool %s schema missing cursor property", name)
		}
		cursor, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("tool %s cursor type = %T, want map[string]any", name, raw)
		}
		return cursor
	}

	for _, tc := range []struct {
		name  string
		props []string
	}{
		{"search_file_content", []string{"repo_id", "relative_path"}},
		{"search_entity_content", []string{"repo_id", "relative_path", "start_line", "entity_id"}},
		{"search_dockerfile_installs", []string{"basis", "repo_id", "relative_path", "start_line", "entity_id"}},
	} {
		cursor := cursorOf(t, tc.name)
		if got := cursor["additionalProperties"]; got != false {
			t.Errorf("tool %s cursor additionalProperties = %#v, want false (forwarded cursor strict-decodes)", tc.name, got)
		}
		raw, ok := cursor["properties"]
		if !ok {
			t.Fatalf("tool %s cursor has no properties", tc.name)
		}
		props, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("tool %s cursor properties type = %T, want map[string]any", tc.name, raw)
		}
		for _, want := range tc.props {
			if _, ok := props[want]; !ok {
				t.Errorf("tool %s cursor missing property %q (decoded cursor struct field)", tc.name, want)
			}
		}
		if got, want := len(props), len(tc.props); got != want {
			t.Errorf("tool %s cursor property count = %d, want %d (exactly the decoded cursor struct fields)", tc.name, got, want)
		}
	}
}
