// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import "testing"

func TestProvenanceFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "VulnerabilityAffectedPackageFactWithSource",
		VulnerabilityAffectedPackageFactWithSource("s-1", "CVE-2026-0001", "osv", "OSV-1", PackageID, "npm", "example", "1.2.3", "1.3.0"), "s-1")
	mustEnvelope(t, "VulnerabilityAffectedPackageMultiFixed",
		VulnerabilityAffectedPackageMultiFixed("s-2", "CVE-2026-0001", "osv", "OSV-1", PackageID, "npm", "example",
			[]string{"1.3.0", "2.0.1"}), "s-2")
	mustEnvelope(t, "VulnerabilityCVEFactWithProvenance",
		VulnerabilityCVEFactWithProvenance("s-3", "CVE-2026-0001", "osv", "OSV-1", 9.8, CriticalV31Vector,
			"CRITICAL", "2026-01-02T00:00:00Z"), "s-3")
	withdrawn := VulnerabilityCVEFactWithdrawn("s-4", "CVE-2026-0001", "osv", "OSV-1", 9.8,
		"CRITICAL", "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z")
	mustEnvelope(t, "VulnerabilityCVEFactWithdrawn", withdrawn, "s-4")
}
