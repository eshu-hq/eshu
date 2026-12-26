// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"strings"
	"testing"
)

// TestDefaultRegistryReviewdAuthorsBotOnly pins that ESHU_REVIEWD_AUTHORS
// defaults to bot-only GitHub logins (no personal maintainer handles) while
// still allowing explicit operator overrides.
func TestDefaultRegistryReviewdAuthorsBotOnly(t *testing.T) {
	t.Parallel()

	const name = "ESHU_REVIEWD_AUTHORS"
	const wantDefault = "reviewd[bot],eshu-reviewd[bot]"

	r := Default()
	entry, ok := r.Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarString || entry.Subsystem != "push-hooks" || entry.Default != wantDefault || entry.Deprecated {
		t.Fatalf("%s = type %q default %q subsystem %q deprecated %t; want %q %q push-hooks active",
			name, entry.Type, entry.Default, entry.Subsystem, entry.Deprecated, VarString, wantDefault)
	}
	if !strings.Contains(entry.Description, "ci-gates pre-enqueue-check") || strings.Contains(entry.Description, "pre-enqueue-check.sh") {
		t.Fatalf("%s description = %q; want ci-gates pre-enqueue-check reference without retired pre-enqueue-check.sh", name, entry.Description)
	}
	for _, author := range strings.Split(entry.Default, ",") {
		if !strings.HasSuffix(author, "[bot]") {
			t.Fatalf("%s default author %q is not a bot account", name, author)
		}
	}
	if findings := r.Validate(map[string]string{name: "custom-reviewer"}, true); len(findings) != 0 {
		t.Fatalf("Validate(%s=custom-reviewer) = %+v, want none", name, findings)
	}
}
