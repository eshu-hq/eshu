// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sourcetool

import (
	"testing"
)

func TestIsValidAcceptsCanonicalTokens(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"terraform", "helm", "kubernetes", "unknown"} {
		if !IsValid(token) {
			t.Errorf("IsValid(%q) = false, want true", token)
		}
	}
}

func TestIsValidRejectsUnknownTokens(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"", "Terraform", "TERRAFORM", "notatool", "saltstack"} {
		if IsValid(token) {
			t.Errorf("IsValid(%q) = true, want false", token)
		}
	}
}

func TestCanonicalHasNoDuplicates(t *testing.T) {
	t.Parallel()

	seen := make(map[string]int, len(Canonical))
	for i, tok := range Canonical {
		if prev, dup := seen[tok]; dup {
			t.Errorf("Canonical[%d]=%q duplicates Canonical[%d]", i, tok, prev)
		}
		seen[tok] = i
	}
}

func TestCanonicalIncludesUnknown(t *testing.T) {
	t.Parallel()

	if !IsValid("unknown") {
		t.Error(`Canonical must include "unknown" as the explicit fallback token`)
	}
}

func TestIsValidAcceptsCrossplane(t *testing.T) {
	t.Parallel()

	// crossplane stamps CROSSPLANE_PACKAGE_INSTALL / _DEPENDENCY edges
	// (issue #12641); an edge stamped with a token outside Canonical is
	// rejected by the cross-repo source-tool snapshot gate.
	if !IsValid("crossplane") {
		t.Error(`Canonical must include "crossplane"`)
	}
	if IsValid("Crossplane") {
		t.Error(`IsValid("Crossplane") = true; tokens are lowercase-only`)
	}
}

func TestIsValidAcceptsComposer(t *testing.T) {
	t.Parallel()

	if !IsValid("composer") {
		t.Error(`Canonical must include "composer"`)
	}
	if IsValid("Composer") {
		t.Error(`IsValid("Composer") = true; tokens are lowercase-only`)
	}
}
