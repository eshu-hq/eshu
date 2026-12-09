// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
)

// TestNolintExoticTrailingSpellings pins the #12413 P2
// normalization: trailing `// nolint:` and `//nolint/` directives
// must normalize to the same precise identity as the canonical
// `//nolint:` spelling — the same linter list and the same
// suppressed-line attribution — while a missing #ref still reports
// (every source below lacks one, so each must yield its hit).
func TestNolintExoticTrailingSpellings(t *testing.T) {
	for text, want := range map[string]string{
		"//nolint:wrapcheck // legacy":  "wrapcheck",
		"// nolint:wrapcheck // legacy": "wrapcheck",
		"//nolint/wrapcheck // legacy":  "wrapcheck",
		"// nolint/wrapcheck // legacy": "wrapcheck",
		"//nolint // legacy":            "*",
		"// nolint // legacy":           "*",
	} {
		if got := nolintLinters(text); got != want {
			t.Errorf("nolintLinters(%q) = %q, want %q", text, got, want)
		}
	}

	body := func(marker string) string {
		return "package p\n\nfunc A() int {\n\treturn f() " + marker + " // legacy\n\treturn 0\n}\n\nfunc f() int { return 1 }\n"
	}
	canonical := nolintIDs(t, body("//nolint:wrapcheck"))
	if len(canonical) != 1 {
		t.Fatalf("canonical hits = %v, want exactly 1 (missing #ref must report)", canonical)
	}
	for _, marker := range []string{"// nolint:wrapcheck", "//nolint/wrapcheck"} {
		got := nolintIDs(t, body(marker))
		if len(got) != 1 {
			t.Fatalf("hits for %q = %v, want exactly 1 (missing #ref must report)", marker, got)
		}
		if got[0] != canonical[0] {
			t.Errorf("identity(%q) = %q, want canonical %q", marker, got[0], canonical[0])
		}
		if !strings.Contains(got[0], ":wrapcheck:") {
			t.Errorf("identity(%q) = %q, want linter list wrapcheck, not *", marker, got[0])
		}
	}
}
