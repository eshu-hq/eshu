// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import "testing"

func TestProductFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "VulnerabilityAffectedProductFact",
		VulnerabilityAffectedProductFact("p-1", "CVE-2026-0001", ImpactProductCriteria, ImpactMatchCriteriaID, true), "p-1")
	mustEnvelope(t, "VulnerabilityAffectedProductWithRangeFact",
		VulnerabilityAffectedProductWithRangeFact("p-2", "CVE-2026-0001", ImpactProductCriteria, ImpactMatchCriteriaID,
			true, "1.0.0", "", "", "1.4.2"), "p-2")
	mustEnvelope(t, "NVDAffectedProductFactWithLogic",
		NVDAffectedProductFactWithLogic("p-3", "CVE-2026-0001", ImpactProductCriteria, ImpactMatchCriteriaID,
			NVDLogicalContext{}), "p-3")

	evidence := OwnedSBOMProductEvidence()
	if len(evidence) == 0 {
		t.Fatal("OwnedSBOMProductEvidence returned no envelopes")
	}
}
