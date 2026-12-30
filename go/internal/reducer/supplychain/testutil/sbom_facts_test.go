// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import "testing"

func TestSBOMFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "SBOMComponentCPEImpactFact",
		SBOMComponentCPEImpactFact("c-1", "doc-1", HostSBOMCriteria), "c-1")
	mustEnvelope(t, "SBOMComponentCPEWithVersionFact",
		SBOMComponentCPEWithVersionFact("c-2", "doc-1", HostSBOMCriteria, "1.4.2", ImpactPURL), "c-2")
	mustEnvelope(t, "SBOMComponentImpactFactWithPackageID",
		SBOMComponentImpactFactWithPackageID("c-3", "doc-1", ImpactPURL, PackageID), "c-3")
	mustEnvelope(t, "SBOMComponentImpactFactWithPackageIDVersion",
		SBOMComponentImpactFactWithPackageIDVersion("c-4", "doc-1", ImpactPURL, PackageID, "1.2.3"), "c-4")
	mustEnvelope(t, "ContainerImageIdentityImpactFactWithSourceRepositoryIDs",
		ContainerImageIdentityImpactFactWithSourceRepositoryIDs("img-1", ImpactSubjectDigest, "registry.example/api", RepositoryID), "img-1")
	mustEnvelope(t, "ContainerImageIdentityImpactFactWithBuildProvenance",
		ContainerImageIdentityImpactFactWithBuildProvenance("img-2", ImpactSubjectDigest, "registry.example/api", RepositoryID, RepositoryID), "img-2")

	guard := SBOMVersionGuardEnvelopes("1.2.3", ImpactPURL)
	if len(guard) == 0 {
		t.Fatal("SBOMVersionGuardEnvelopes returned no envelopes")
	}
}
