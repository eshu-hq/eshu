// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields_test

import (
	"encoding/json"
	"testing"

	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	"github.com/eshu-hq/eshu/go/internal/mcp/fields"
)

func TestInjectCopiesSchemas(t *testing.T) {
	t.Parallel()

	shared := map[string]any{"type": "object", "properties": map[string]any{"limit": map[string]any{"type": "integer"}}}
	tools := fields.Inject([]toolcontract.ToolDefinition{
		{Name: "a", InputSchema: shared},
		{Name: "b", InputSchema: map[string]any{"type": "object"}},
	})
	for _, tool := range tools {
		properties := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		raw, err := json.Marshal(properties[fields.ArgumentName])
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		want := `{"description":"Optional dot-path field names to include in each returned item (pagination and truth metadata are always preserved).","items":{"type":"string"},"maxItems":64,"type":"array"}`
		if string(raw) != want {
			t.Errorf("%s fields schema = %s, want %s", tool.Name, raw, want)
		}
	}
	if _, mutated := shared["properties"].(map[string]any)[fields.ArgumentName]; mutated {
		t.Error("Inject mutated a shared schema")
	}
}

func TestSplit(t *testing.T) {
	t.Parallel()

	args := map[string]any{"repo_id": "r", "fields": []any{"id"}}
	clean, set, err := fields.Split(args)
	if err != nil || set.Empty() {
		t.Fatalf("Split() = %v, %v, want a set", set, err)
	}
	if _, present := clean["fields"]; present || clean["repo_id"] != "r" {
		t.Errorf("clean args = %#v", clean)
	}
	if _, present := args["fields"]; !present {
		t.Error("Split mutated the caller's arguments")
	}
	for _, empty := range []map[string]any{nil, {"repo_id": "r"}, {"fields": nil}, {"fields": []any{}}} {
		if _, set, err := fields.Split(empty); err != nil || !set.Empty() {
			t.Errorf("Split(%v) = %v, %v, want empty", empty, set, err)
		}
	}
	for _, bad := range []any{"id", 3, []any{1}, []any{"a b"}} {
		if _, _, err := fields.Split(map[string]any{"fields": bad}); err == nil {
			t.Errorf("Split(fields=%v) error = nil", bad)
		}
	}
}
