// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import "testing"

func TestVersionMatchBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "VulnerabilityAffectedPackageMalformedRangeFact",
		VulnerabilityAffectedPackageMalformedRangeFact("r-1", "CVE-2026-0001", PackageID, "npm", "example", "1.0.0", "1.3.0"), "r-1")
	mustEnvelope(t, "VulnerabilityAffectedPackageMavenRangeFact",
		VulnerabilityAffectedPackageMavenRangeFact("r-2", "CVE-2026-0001", "pkg:maven/example", "[1.0,1.3)", "1.3.0"), "r-2")
	mustEnvelope(t, "VulnerabilityAffectedPackageRawRangeFact",
		VulnerabilityAffectedPackageRawRangeFact("r-3", "CVE-2026-0001", PackageID, "npm", "example", ">=1.0.0 <1.3.0", "1.3.0"), "r-3")
	AssertContainsString(t, []string{"a", "b"}, "b")
	for value, want := range map[int]int{-5: -1, 0: 0, 7: 1} {
		if got := CompareSign(value); got != want {
			t.Fatalf("CompareSign(%d) = %d, want %d", value, got, want)
		}
	}
}
