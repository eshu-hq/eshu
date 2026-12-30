// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func mustEnvelope(t *testing.T, name string, env facts.Envelope, wantID string) {
	t.Helper()
	if env.FactID != wantID {
		t.Fatalf("%s: FactID = %q, want %q", name, env.FactID, wantID)
	}
	if env.FactKind == "" {
		t.Fatalf("%s: FactKind empty", name)
	}
	if len(env.Payload) == 0 {
		t.Fatalf("%s: payload empty", name)
	}
}

func TestImpactFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "VulnerabilityCVEFact",
		VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8), "cve-1")
	mustEnvelope(t, "VulnerabilityCVEFactWithDates",
		VulnerabilityCVEFactWithDates("cve-2", "CVE-2026-0001", 9.8, CriticalV31Vector,
			"2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"), "cve-2")
	mustEnvelope(t, "VulnerabilityAffectedPackageFact",
		VulnerabilityAffectedPackageFact("aff-1", "CVE-2026-0001", PackageID, "npm", "example", "1.2.3", "1.3.0"), "aff-1")
	mustEnvelope(t, "VulnerabilityAffectedPackageGoRangeFact",
		VulnerabilityAffectedPackageGoRangeFact("aff-2", "CVE-2026-0001", "pkg:golang/example", "example.com/mod", "v1.3.0"), "aff-2")
	mustEnvelope(t, "JVMAffectedPackageRangeFact",
		JVMAffectedPackageRangeFact("aff-3", "CVE-2026-0001", "pkg:maven/example", "example", "[1.0,1.3)", "1.3.0"), "aff-3")
	mustEnvelope(t, "MultiSourceAffectedPackageFact",
		MultiSourceAffectedPackageFact("aff-4", "CVE-2026-0001", PackageID, "npm", "example", "osv", "CVE-2026-0001",
			[]string{"1.3.0"}, ">=1.0.0 <1.3.0"), "aff-4")
	mustEnvelope(t, "PackageVersionFact",
		PackageVersionFact("pv-1", PackageID, ImpactPURL, "1.2.3"), "pv-1")
	mustEnvelope(t, "VulnerabilityEPSSFact",
		VulnerabilityEPSSFact("epss-1", "CVE-2026-0001", "0.5", "0.9"), "epss-1")
	mustEnvelope(t, "VulnerabilityKEVFact",
		VulnerabilityKEVFact("kev-1", "CVE-2026-0001"), "kev-1")
	mustEnvelope(t, "SBOMAttachmentImpactFact",
		SBOMAttachmentImpactFact("sbom-a-1", "doc-1", ImpactSubjectDigest), "sbom-a-1")
	mustEnvelope(t, "SBOMComponentImpactFact",
		SBOMComponentImpactFact("sbom-c-1", "doc-1", ImpactPURL), "sbom-c-1")
	mustEnvelope(t, "ContainerImageIdentityImpactFact",
		ContainerImageIdentityImpactFact("img-1", ImpactSubjectDigest, RepositoryID), "img-1")

	cve := VulnerabilityCVEFact("cve-x", "CVE-2026-0009", 7.5)
	if got := cve.Payload["cve_id"]; got != "CVE-2026-0009" {
		t.Fatalf("cve_id = %v, want CVE-2026-0009", got)
	}
	if got := cve.Payload["advisory_id"]; got != "CVE-2026-0009" {
		t.Fatalf("advisory_id = %v, want the CVE id (collectors always set it)", got)
	}
	aff := VulnerabilityAffectedPackageFact("aff-x", "CVE-2026-0009", PackageID, "npm", "example", "1.2.3", "1.3.0")
	fixed, ok := aff.Payload["fixed_versions"].([]any)
	if !ok || len(fixed) != 1 || fixed[0] != "1.3.0" {
		t.Fatalf("fixed_versions = %v, want [1.3.0]", aff.Payload["fixed_versions"])
	}
}

func TestFilledImpactPayloadIsFullyPopulated(t *testing.T) {
	t.Parallel()

	payload := FilledImpactPayload(t)
	if payload.CVEID == "" || payload.PackageID == "" {
		t.Fatalf("filled payload missing identity fields: %+v", payload)
	}
}
