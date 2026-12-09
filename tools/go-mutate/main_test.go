// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"testing"
)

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

// TestResolveOutPath proves the -out guard: legitimate targets (a file in an
// existing directory, including a traversal that normalizes back inside it)
// resolve to the cleaned absolute path, while an empty value, a missing
// parent directory, a traversal escaping to a missing parent, and a parent
// that is a file rather than a directory are all wrapped errors, never a
// write to an unintended location.
func TestResolveOutPath(t *testing.T) {
	dir := t.TempDir()

	got, err := resolveOutPath(filepath.Join(dir, "mutant.go"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "mutant.go"); got != want {
		t.Fatalf("resolveOutPath = %q, want %q", got, want)
	}

	got, err = resolveOutPath(filepath.Join(dir, "sub", "..", "mutant.go"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "mutant.go"); got != want {
		t.Fatalf("resolveOutPath traversal = %q, want normalized %q", got, want)
	}

	for name, out := range map[string]string{
		"empty":          "",
		"missing parent": filepath.Join(dir, "no-such-dir", "mutant.go"),
		"escaping root":  filepath.Join(dir, "..", "go-mutate-no-such-parent", "mutant.go"),
	} {
		if _, err := resolveOutPath(out); err == nil {
			t.Fatalf("resolveOutPath(%s %q) succeeded, want error", name, out)
		}
	}

	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveOutPath(filepath.Join(blocker, "mutant.go")); err == nil {
		t.Fatalf("resolveOutPath under a file parent succeeded, want error")
	}
}
