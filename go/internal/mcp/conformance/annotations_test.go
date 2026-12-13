// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp"
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
)

// allTools is every tool any surface can advertise: the read-only registry
// plus the router meta-tools find_tool and call_tool.
func allTools() []mcp.ToolDefinition {
	return append(mcp.ReadOnlyTools(), router.Tools()...)
}

// restrictedTopLevelKeywords are JSON Schema keywords OpenAI function calling
// rejects at the top level of a tool's parameters.
var restrictedTopLevelKeywords = []string{"oneOf", "anyOf", "allOf", "enum", "not"}

// TestEveryToolDeclaresReadOnlyAnnotations pins the MCP hints every tool
// must carry: a title, read-only, non-destructive, idempotent, closed world.
func TestEveryToolDeclaresReadOnlyAnnotations(t *testing.T) {
	t.Parallel()

	tools := allTools()
	if len(tools) != len(mcp.ReadOnlyTools())+2 {
		t.Fatalf("router.Tools() added %d tools, want find_tool and call_tool", len(tools)-len(mcp.ReadOnlyTools()))
	}
	for _, tool := range tools {
		for _, problem := range annotationProblems(tool) {
			t.Errorf("%s: %s", tool.Name, problem)
		}
	}
}

// annotationProblems lists every way a tool's annotations miss the contract.
func annotationProblems(tool mcp.ToolDefinition) []string {
	a := tool.Annotations
	if a == nil {
		return []string{"annotations are nil"}
	}
	var out []string
	if a.Title == "" {
		out = append(out, "annotations.title is empty")
	}
	for _, hint := range []struct {
		name string
		got  *bool
		want bool
	}{
		{"readOnlyHint", a.ReadOnlyHint, true},
		{"destructiveHint", a.DestructiveHint, false},
		{"idempotentHint", a.IdempotentHint, true},
		{"openWorldHint", a.OpenWorldHint, false},
	} {
		if hint.got == nil || *hint.got != hint.want {
			out = append(out, fmt.Sprintf("annotations.%s = %v, want %v", hint.name, deref(hint.got), hint.want))
		}
	}
	return out
}

func deref(b *bool) any {
	if b == nil {
		return "unset"
	}
	return *b
}

// TestNoToolDeclaresOutputSchema keeps outputSchema off every tool until all
// non-error results carry structuredContent: a client rejects a success
// without structuredContent from a tool that declares one, and the dual
// shape drops structuredContent when both copies exceed the budget.
func TestNoToolDeclaresOutputSchema(t *testing.T) {
	t.Parallel()

	for _, tool := range allTools() {
		if tool.OutputSchema != nil {
			t.Errorf("%s declares outputSchema", tool.Name)
		}
	}
}

// TestEveryToolDeclaresFieldsProjection pins the optional fields argument:
// an array of strings on every tool's input schema.
func TestEveryToolDeclaresFieldsProjection(t *testing.T) {
	t.Parallel()

	for _, tool := range allTools() {
		props, _ := jsonSchema(t, tool)["properties"].(map[string]any)
		fields, ok := props["fields"].(map[string]any)
		if !ok {
			t.Errorf("%s: inputSchema has no fields property", tool.Name)
			continue
		}
		items, _ := fields["items"].(map[string]any)
		if fields["type"] != "array" || items["type"] != "string" {
			t.Errorf("%s: fields = %v, want {type: array, items: {type: string}}", tool.Name, fields)
		}
	}
}

// TestEveryToolSchemaHasValidBounds rejects restricted top-level keywords and
// contradictory or negative numeric bounds anywhere in an input schema.
func TestEveryToolSchemaHasValidBounds(t *testing.T) {
	t.Parallel()

	for _, tool := range allTools() {
		schema := jsonSchema(t, tool)
		if schema["type"] != "object" {
			t.Errorf("%s: inputSchema type = %v, want object", tool.Name, schema["type"])
		}
		for _, keyword := range restrictedTopLevelKeywords {
			if _, ok := schema[keyword]; ok {
				t.Errorf("%s: inputSchema uses top-level %s", tool.Name, keyword)
			}
		}
		for _, problem := range boundProblems("inputSchema", schema) {
			t.Errorf("%s: %s", tool.Name, problem)
		}
	}
}

// boundProblems walks a schema and reports minimum > maximum and negative
// maximum on any node.
func boundProblems(where string, node any) []string {
	var out []string
	switch v := node.(type) {
	case map[string]any:
		minimum, hasMin := v["minimum"].(float64)
		maximum, hasMax := v["maximum"].(float64)
		if hasMin && hasMax && minimum > maximum {
			out = append(out, fmt.Sprintf("%s: minimum %v > maximum %v", where, minimum, maximum))
		}
		if hasMax && maximum < 0 {
			out = append(out, fmt.Sprintf("%s: negative maximum %v", where, maximum))
		}
		for key, child := range v {
			out = append(out, boundProblems(where+"."+key, child)...)
		}
	case []any:
		for i, child := range v {
			out = append(out, boundProblems(fmt.Sprintf("%s[%d]", where, i), child)...)
		}
	}
	return out
}

func TestBoundProblemsFindsContradictions(t *testing.T) {
	t.Parallel()

	schema := map[string]any{"properties": map[string]any{
		"limit": map[string]any{"minimum": float64(10), "maximum": float64(1)},
		"depth": map[string]any{"maximum": float64(-1)},
		"ok":    map[string]any{"minimum": float64(1), "maximum": float64(5)},
	}}
	if got := boundProblems("s", schema); len(got) != 2 {
		t.Fatalf("boundProblems = %v, want 2 problems", got)
	}
}

func TestAnnotationProblemsFindsWrongHints(t *testing.T) {
	t.Parallel()

	yes, no := true, false
	bad := mcp.ToolDefinition{Name: "x", Annotations: &toolcontract.ToolAnnotations{ReadOnlyHint: &no, DestructiveHint: &yes, IdempotentHint: &yes}}
	if got := annotationProblems(bad); len(got) != 4 {
		t.Fatalf("annotationProblems = %v, want title, readOnly, destructive, openWorld", got)
	}
	if got := annotationProblems(mcp.ToolDefinition{Name: "y"}); len(got) != 1 {
		t.Fatalf("nil annotations = %v, want one problem", got)
	}
}
