// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"strings"
	"testing"
)

// TestImpactAdvisoryParameterDocumentsMemberMatching pins #11103 Part 1:
// the three OpenAPI advisory_id parameters describe the widened
// advisory_group_members matching, not exact-only matching.
func TestImpactAdvisoryParameterDocumentsMemberMatching(t *testing.T) {
	t.Parallel()

	const want = "matches the canonical advisory name or any source record id in advisory_group_members"
	if got := strings.Count(impactFindings, want); got != 1 {
		t.Fatalf("impactFindings advisory descriptions = %d, want 1 widened", got)
	}
	if got := strings.Count(ImpactAggregate, want); got != 2 {
		t.Fatalf("ImpactAggregate advisory descriptions = %d, want 2 widened", got)
	}
	if strings.Contains(impactFindings+ImpactAggregate, "Exact source advisory identifier") {
		t.Fatal("OpenAPI still advertises exact-only advisory matching")
	}
}
