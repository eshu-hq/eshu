// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"strings"
	"testing"
)

// TestScannerContractAdvisoryBackingScopesMemberMatching pins #11103
// Part 1: only impact_findings, impact_count, and impact_inventory widen
// to advisory_group_members; impact_explain stays canonical-only.
func TestScannerContractAdvisoryBackingScopesMemberMatching(t *testing.T) {
	t.Parallel()

	contract := vulnerabilityScannerReadContract()
	filters, ok := contract["filters"].([]vulnerabilityScannerFilterContract)
	if !ok {
		t.Fatalf("filters = %T, want []vulnerabilityScannerFilterContract", contract["filters"])
	}
	for _, filter := range filters {
		if filter.Name != "advisory" {
			continue
		}
		for _, want := range []string{"impact_findings", "impact_count", "impact_inventory", "advisory_group_members", "impact_explain matches only the canonical advisory_id or cve_id"} {
			if !strings.Contains(filter.Backing, want) {
				t.Fatalf("advisory backing = %q, want %q", filter.Backing, want)
			}
		}
		if strings.Contains(filter.Backing, "impact routes match") {
			t.Fatalf("advisory backing still overclaims all impact routes: %q", filter.Backing)
		}
		return
	}
	t.Fatal("advisory filter contract missing")
}
