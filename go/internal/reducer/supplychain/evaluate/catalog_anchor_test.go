// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsConsumesDeploymentOnlyExactServiceCatalogEvidence(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1548", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1548", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		platformMaterializationImpactFact("deployment-1", testutil.RepositoryID, "deployment:example-api"),
		serviceCatalogCorrelationRepositoryScopeImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			string(servicecatalog.ServiceCatalogCorrelationExact),
			"matches",
			false,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1548"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.DeploymentIDs, "deployment:example-api")
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.PlatformMaterializationFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "catalog-1")
	testutil.AssertContainsString(t, got.MissingEvidence, "service/workload catalog anchor missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity from repository-only catalog evidence", got.ServiceIDs)
	}
	if len(got.WorkloadIDs) != 0 {
		t.Fatalf("WorkloadIDs = %#v, want no fabricated workload identity from repository-only catalog evidence", got.WorkloadIDs)
	}
}

func TestBuildSupplyChainImpactFindingsClearsCatalogAnchorMissingWhenOperationalAnchorsExist(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1693", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1693", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		platformMaterializationImpactFact("deployment-1", testutil.RepositoryID, "deployment:example-api"),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			"",
			"",
			string(servicecatalog.ServiceCatalogCorrelationExact),
			"matches",
			false,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1693"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.DeploymentIDs, "deployment:example-api")
	testutil.AssertContainsString(t, got.CatalogEntityRefs, "api:default/example-api")
	testutil.AssertContainsString(t, got.CatalogOwnerRefs, "team:default/platform")
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.PlatformMaterializationFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.MissingEvidence, "environment evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service/workload catalog anchor missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity from catalog entity evidence", got.ServiceIDs)
	}
}
