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
