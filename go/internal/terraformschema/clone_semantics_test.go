// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformschema

import "testing"

func TestCopyAttributeMapSemantics(t *testing.T) {
	if got := copyAttributeMap(nil); got == nil || len(got) != 0 {
		t.Fatalf("copyAttributeMap(nil) = %v, want non-nil empty", got)
	}
	if got := copyAttributeMap(map[string]AttributeSchema{}); got == nil || len(got) != 0 {
		t.Fatalf("copyAttributeMap(empty) = %v, want non-nil empty", got)
	}
	src := map[string]AttributeSchema{"k": {Type: "string"}}
	got := copyAttributeMap(src)
	got["k"] = AttributeSchema{Type: "mutated"}
	if src["k"].Type != "string" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

func TestValueOrDefaultNoTrim(t *testing.T) {
	if got := valueOrDefault("", "fallback"); got != "fallback" {
		t.Fatalf("empty: got %q", got)
	}
	if got := valueOrDefault("x", "fallback"); got != "x" {
		t.Fatalf("value: got %q", got)
	}
	if got := valueOrDefault(" ", "fallback"); got != " " {
		t.Fatalf("space must not be trimmed: got %q", got)
	}
}
