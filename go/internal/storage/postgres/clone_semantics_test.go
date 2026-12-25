// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "testing"

func TestFirstStringNoTrim(t *testing.T) {
	if got := firstString("", "fallback"); got != "fallback" {
		t.Fatalf("empty: got %q", got)
	}
	if got := firstString("x", "fallback"); got != "x" {
		t.Fatalf("value: got %q", got)
	}
	if got := firstString(" ", "fallback"); got != " " {
		t.Fatalf("space must not be trimmed: got %q", got)
	}
}
