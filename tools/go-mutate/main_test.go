// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

// TestParseLines proves the -lines spec parser: an empty spec disables
// filtering, singles and ranges expand to the exact 1-based set, and
// malformed specs are errors, never a silent empty filter.
func TestParseLines(t *testing.T) {
	got, err := parseLines("")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("parseLines(empty) = %v, want nil (filtering disabled)", got)
	}

	got, err = parseLines(" 12, 14-16 ,20 ")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []int{12, 14, 15, 16, 20} {
		if !got[line] {
			t.Fatalf("parseLines missing line %d in %v", line, got)
		}
	}
	if len(got) != 5 {
		t.Fatalf("parseLines = %v, want exactly 5 lines", got)
	}

	for _, bad := range []string{"0", "-3", "5-2", "x", "1-x", "1,,2"} {
		if _, err := parseLines(bad); err == nil {
			t.Fatalf("parseLines(%q) succeeded, want error", bad)
		}
	}
}
