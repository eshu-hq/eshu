// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolprobe

import (
	"reflect"
	"testing"
)

func TestArgumentsOrdersRequiredThenAllThenEmpty(t *testing.T) {
	t.Parallel()
	schema := map[string]any{
		"type":     "object",
		"required": []any{"repo_id"},
		"properties": map[string]any{
			"repo_id": map[string]any{"type": "string"},
			"limit":   map[string]any{"type": "integer", "minimum": 5.0, "maximum": 100.0},
			"mode":    map[string]any{"enum": []any{"fast", "full"}},
		},
	}
	got := Arguments(schema)
	want := []map[string]any{
		{"repo_id": "<repo_id>"},
		{"repo_id": "<repo_id>", "limit": 5, "mode": "fast"},
		{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Arguments(schema) = %v, want %v", got, want)
	}
}

func TestArgumentsToleratesNonObjectSchemas(t *testing.T) {
	t.Parallel()
	for _, schema := range []any{nil, "nope", map[string]any{}} {
		got := Arguments(schema)
		if len(got) != 3 || len(got[0]) != 0 || len(got[1]) != 0 || len(got[2]) != 0 {
			t.Fatalf("Arguments(%v) = %v, want three empty maps", schema, got)
		}
	}
}
