// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package str

import "testing"

func TestPayloadStr(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"present": "  hello  ",
		"nil":     nil,
		"int":     42,
	}
	if got := PayloadStr(payload, "present"); got != "hello" {
		t.Fatalf("PayloadStr(present) = %q, want hello", got)
	}
	if got := PayloadStr(payload, "nil"); got != "" {
		t.Fatalf("PayloadStr(nil) = %q, want empty", got)
	}
	if got := PayloadStr(payload, "missing"); got != "" {
		t.Fatalf("PayloadStr(missing) = %q, want empty", got)
	}
	if got := PayloadStr(payload, "int"); got != "42" {
		t.Fatalf("PayloadStr(int) = %q, want 42", got)
	}
}

func TestPayloadMap(t *testing.T) {
	t.Parallel()

	nested := map[string]any{"a": "1"}
	payload := map[string]any{"nested": nested, "str": "x", "nil": nil}
	if got := PayloadMap(payload, "nested"); len(got) != 1 || got["a"] != "1" {
		t.Fatalf("PayloadMap(nested) = %v, want map[a:1]", got)
	}
	if got := PayloadMap(payload, "str"); got != nil {
		t.Fatalf("PayloadMap(str) = %v, want nil", got)
	}
	if got := PayloadMap(payload, "nil"); got != nil {
		t.Fatalf("PayloadMap(nil) = %v, want nil", got)
	}
	if got := PayloadMap(payload, "missing"); got != nil {
		t.Fatalf("PayloadMap(missing) = %v, want nil", got)
	}
	if got := PayloadMap(nil, "nested"); got != nil {
		t.Fatalf("PayloadMap(nil payload) = %v, want nil", got)
	}
}

func TestMapSlice(t *testing.T) {
	t.Parallel()

	direct := []map[string]any{{"a": "1"}}
	if got := MapSlice(direct); len(got) != 1 || got[0]["a"] != "1" {
		t.Fatalf("MapSlice(direct) = %v, want [{a:1}]", got)
	}
	mixed := []any{map[string]any{"b": "2"}, "skip", nil}
	if got := MapSlice(mixed); len(got) != 1 || got[0]["b"] != "2" {
		t.Fatalf("MapSlice(mixed) = %v, want [{b:2}]", got)
	}
	if got := MapSlice("nope"); got != nil {
		t.Fatalf("MapSlice(string) = %v, want nil", got)
	}
	if got := MapSlice(nil); got != nil {
		t.Fatalf("MapSlice(nil) = %v, want nil", got)
	}
}

func TestSemanticPayloadStringSlice(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"strings": []string{"  a  ", "", "b"},
		"anys":    []any{"  x  ", 42, "", nil},
		"empty":   []string{"", "  "},
		"scalar":  "solo",
	}
	if got := SemanticPayloadStringSlice(payload, "strings"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("SemanticPayloadStringSlice(strings) = %q, want [a b]", got)
	}
	if got := SemanticPayloadStringSlice(payload, "anys"); len(got) != 1 || got[0] != "x" {
		t.Fatalf("SemanticPayloadStringSlice(anys) = %q, want [x]", got)
	}
	if got := SemanticPayloadStringSlice(payload, "empty"); got != nil {
		t.Fatalf("SemanticPayloadStringSlice(empty) = %v, want nil", got)
	}
	if got := SemanticPayloadStringSlice(payload, "scalar"); got != nil {
		t.Fatalf("SemanticPayloadStringSlice(scalar) = %v, want nil", got)
	}
	if got := SemanticPayloadStringSlice(payload, "missing"); got != nil {
		t.Fatalf("SemanticPayloadStringSlice(missing) = %v, want nil", got)
	}
	if got := SemanticPayloadStringSlice(nil, "strings"); got != nil {
		t.Fatalf("SemanticPayloadStringSlice(nil payload) = %v, want nil", got)
	}
}
