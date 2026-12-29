// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package str_test

import (
	"testing"

	textutil "github.com/eshu-hq/eshu/go/internal/contract/str"
)

func TestFirstNonEmpty(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values []string
		want   string
	}{
		{name: "no arguments", values: nil, want: ""},
		{name: "single empty", values: []string{""}, want: ""},
		{name: "only whitespace", values: []string{" ", "\t", "\n\r "}, want: ""},
		{name: "first value wins", values: []string{"first", "second"}, want: "first"},
		{name: "skips empty and whitespace", values: []string{"", " \t\n ", "found", "later"}, want: "found"},
		{name: "trims winning value", values: []string{" ", "  trimmed value\t\n", "fallback"}, want: "trimmed value"},
		{name: "last value fallback", values: []string{"", " ", "last"}, want: "last"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := textutil.FirstNonEmpty(tc.values...); got != tc.want {
				t.Fatalf("FirstNonEmpty(%q) = %q, want %q", tc.values, got, tc.want)
			}
		})
	}
}
