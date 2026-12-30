// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsAttachesRepositoryScopedOperationalAnchors(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1668", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1668", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			testutil.ImpactServiceID,
			testutil.ImpactWorkloadID,
			string(servicecatalog.ServiceCatalogCorrelationExact),
			"matches",
			false,
		),
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"registry.example/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1668"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.ServiceIDs, testutil.ImpactServiceID)
	testutil.AssertContainsString(t, got.Environments, testutil.ImpactEnv)
	testutil.AssertContainsString(t, got.CatalogEntityRefs, "api:default/example-api")
	testutil.AssertContainsString(t, got.CatalogOwnerRefs, "team:default/platform")
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, cicdrun.CICDRunCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "deploy-1")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "runtime deployment evidence not linked to vulnerable package")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "environment evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	if got.RuntimeReachability == "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, must not promote without package-to-image proof", got.RuntimeReachability)
	}
}

func TestBuildSupplyChainImpactFindingsDoesNotAttachRepositoryOnlyEnvironment(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1669", 8.7),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1669", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"registry.example/api@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1669"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if len(got.Environments) != 0 {
		t.Fatalf("Environments = %#v, want no environment without workload, service, or deployment anchor", got.Environments)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service evidence missing")
}

func TestBuildSupplyChainImpactFindingsKeepsProvenanceOnlyDeploymentEnvironmentMissing(t *testing.T) {
	t.Parallel()

	deployment := testutil.CICDRunCorrelationImpactFact(
		"deploy-1",
		"",
		"",
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationDerived),
	)
	deployment.Payload["provenance_only"] = true
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1670", 8.9),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1670", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		deployment,
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1670"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if len(got.Environments) != 0 {
		t.Fatalf("Environments = %#v, want no environment from provenance-only deployment evidence", got.Environments)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "deployment evidence provenance-only")
	testutil.AssertContainsString(t, got.MissingEvidence, "runtime deployment evidence not linked to vulnerable package")
}
