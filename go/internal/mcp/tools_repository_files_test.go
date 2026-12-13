// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"strings"
	"testing"
)

func TestRepositoryFilesToolIsRegistered(t *testing.T) {
	t.Parallel()

	tool := requireToolDefinition(t, "list_repository_files")
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map[string]any", tool.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties type = %T, want map[string]any", schema["properties"])
	}
	for _, field := range []string{"repo_id", "language", "path", "recursive", "ref", "limit", "cursor"} {
		if _, ok := properties[field]; !ok {
			t.Fatalf("tool properties missing %q", field)
		}
	}
	limitSchema, _ := properties["limit"].(map[string]any)
	if got, want := limitSchema["minimum"], 1; got != want {
		t.Fatalf("limit.minimum = %#v, want %#v", got, want)
	}
	if got, want := limitSchema["maximum"], 1000; got != want {
		t.Fatalf("limit.maximum = %#v, want %#v", got, want)
	}
}

func TestRepositoryFilesToolRequiresRepoID(t *testing.T) {
	t.Parallel()

	tool := requireToolDefinition(t, "list_repository_files")
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map[string]any", tool.InputSchema)
	}
	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("required type = %T, want []string", schema["required"])
	}
	found := false
	for _, f := range required {
		if f == "repo_id" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("required = %#v, want repo_id listed", required)
	}
}

func TestRepositoryFilesToolLanguageIsOptional(t *testing.T) {
	t.Parallel()

	tool := requireToolDefinition(t, "list_repository_files")
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map[string]any", tool.InputSchema)
	}
	required, _ := schema["required"].([]string)
	for _, f := range required {
		if f == "language" {
			t.Fatalf("language is listed as required; it must be optional")
		}
	}
}

// TestIndexedFilesRuleInFileToolDescriptions pins the indexed-file rule into
// every tool that reads the file index, so a "file not found" is never
// mistaken for "Eshu cannot see dotfiles" (#8808).
func TestIndexedFilesRuleInFileToolDescriptions(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"list_repository_files", "get_file_content", "get_file_lines", "search_file_content"} {
		desc := requireToolDefinition(t, name).Description
		for _, want := range []string{
			"parser-registry name, prefix, extension, or documentation format",
			"Dotfiles are not hidden",
			".gitmodules",
			"CODEOWNERS",
			"gitignored",
			".eshuignore",
			"default-pruned",
			".eslintrc.js",
			".github/workflows/ci.yml",
			"for example",
			"eshuignore.md#default-skips",
			".env",
			"may simply not be indexed",
			"symlink whose target fails admission",
		} {
			if !strings.Contains(desc, want) {
				t.Errorf("%s description missing %q", name, want)
			}
		}
	}
}
