// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

// marker is the work-marker word, assembled so the repo scan for stray
// markers in test files does not flag this fixture.
const marker = "TO" + "DO"

func TestFillerReason(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		ident   string
		doc     string
		rejects bool
	}{
		{"ellipsis after name", "Foo", "// Foo ...\n", true},
		{"unicode ellipsis", "Foo", "// Foo …\n", true},
		{"name only", "Foo", "// Foo\n", true},
		{"name with period", "Foo", "// Foo.\n", true},
		{"bare marker", "Foo", "// " + marker + "\n", true},
		{"marker with note", "Foo", "// " + marker + ": document this\n", true},
		{"name then marker", "Foo", "// Foo " + marker + "\n", true},
		{"FIXME", "Foo", "// FIXME\n", true},
		{"empty comment", "Foo", "//\n", true},
		{"block comment filler", "Foo", "/* Foo ... */", true},
		{"name then filler words", "Foo", "// Foo is ...\n", true},
		{"real sentence", "Foo", "// Foo returns the number of queued items.\n", false},
		{"real multi-line", "Foo", "// Foo does a thing.\n//\n// " + marker + "(#12): split it.\n", false},
		{"name mentioned mid sentence", "Foo", "// Foo is a ... wrapper that retries.\n", false},
		{"marker word inside a real sentence", "Foo", "// Foo reports the " + marker + " count for a repository.\n", false},
	}
	for _, tc := range cases {
		got := placeholderReason(tc.ident, tc.doc)
		if tc.rejects && got == "" {
			t.Errorf("%s: placeholderReason(%q, %q) = \"\", want a reason", tc.name, tc.ident, tc.doc)
		}
		if !tc.rejects && got != "" {
			t.Errorf("%s: placeholderReason(%q, %q) = %q, want accepted", tc.name, tc.ident, tc.doc, got)
		}
	}
}
