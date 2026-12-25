// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readport

import (
	"context"
	"testing"
)

type plainReader struct{}

func (plainReader) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (plainReader) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

type configurableReader struct {
	plainReader
	configured bool
}

func (r configurableReader) GraphConfigured() bool { return r.configured }

func TestGraphConfigured(t *testing.T) {
	t.Parallel()
	if GraphConfigured(nil) {
		t.Fatal("GraphConfigured(nil) = true, want false")
	}
	if !GraphConfigured(plainReader{}) {
		t.Fatal("GraphConfigured(plainReader) = false, want true")
	}
	if !GraphConfigured(configurableReader{configured: true}) {
		t.Fatal("GraphConfigured(true) = false, want true")
	}
	if GraphConfigured(configurableReader{configured: false}) {
		t.Fatal("GraphConfigured(false) = true, want false")
	}
}

func TestStringVal(t *testing.T) {
	t.Parallel()
	row := map[string]any{"s": "hello", "n": 42, "nil": nil}
	if got := StringVal(row, "s"); got != "hello" {
		t.Fatalf("StringVal(s) = %q, want hello", got)
	}
	if got := StringVal(row, "n"); got != "42" {
		t.Fatalf("StringVal(n) = %q, want 42", got)
	}
	if got := StringVal(row, "nil"); got != "" {
		t.Fatalf("StringVal(nil) = %q, want empty", got)
	}
	if got := StringVal(row, "missing"); got != "" {
		t.Fatalf("StringVal(missing) = %q, want empty", got)
	}
}
