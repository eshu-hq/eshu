// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

import "testing"

// TestFirstNonEmptyStringTrimsAndPrefersFirst pins the Wave 2 migration of
// FirstNonEmptyString to textutil.FirstNonEmpty: surrounding whitespace is
// trimmed, the first value with non-blank content wins, and all-blank input
// yields "".
func TestFirstNonEmptyStringTrimsAndPrefersFirst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input []string
		want  string
	}{
		{name: "first wins", input: []string{"alpha", "beta"}, want: "alpha"},
		{name: "blank skipped", input: []string{"", "  ", "beta", "alpha"}, want: "beta"},
		{name: "trims winner", input: []string{"  padded  "}, want: "padded"},
		{name: "whitespace only", input: []string{"", "   ", "\t\n"}, want: ""},
		{name: "no values", input: nil, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := FirstNonEmptyString(tc.input...); got != tc.want {
				t.Fatalf("FirstNonEmptyString(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
