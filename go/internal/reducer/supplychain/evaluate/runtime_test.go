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

func TestBuildSupplyChainImpactFindingsConnectsRuntimeEvidencePath(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0598", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0598", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			"registry.example/api@"+testutil.ImpactSubjectDigest,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			testutil.ImpactSubjectDigest,
			"registry.example/api@"+testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			testutil.ImpactServiceID,
			testutil.ImpactWorkloadID,
			string(servicecatalog.ServiceCatalogCorrelationExact),
			"matches",
			false,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0598"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability != "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, want deployed_image", got.RuntimeReachability)
	}
	if got.ImageRef != "registry.example/api@"+testutil.ImpactSubjectDigest {
		t.Fatalf("ImageRef = %q, want digest reference", got.ImageRef)
	}
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.ServiceIDs, testutil.ImpactServiceID)
	testutil.AssertContainsString(t, got.Environments, testutil.ImpactEnv)
	testutil.AssertContainsString(t, got.EvidencePath, cicdrun.CICDRunCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertNotContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
}

func TestBuildSupplyChainImpactFindingsKeepsRepositoryOnlyRuntimeHopsMissing(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0682", 8.8),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0682", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0682"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	if len(got.WorkloadIDs) != 0 {
		t.Fatalf("WorkloadIDs = %#v, want no workload without workload evidence", got.WorkloadIDs)
	}
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no service without service evidence", got.ServiceIDs)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service evidence missing")
}

func TestBuildSupplyChainImpactFindingsAttachesWorkloadIdentityWithoutServiceCatalog(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0680", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0680", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0680"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "workload-1")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "runtime deployment evidence not linked to vulnerable package")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity", got.ServiceIDs)
	}
}

func TestBuildSupplyChainImpactFindingsReportsScopedUnresolvedServiceCatalogEvidence(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1491", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1491", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		serviceCatalogCorrelationRepositoryScopeImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			string(servicecatalog.ServiceCatalogCorrelationUnresolved),
			"missing",
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1491"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertNotContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog evidence unresolved")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity from unresolved service evidence", got.ServiceIDs)
	}
}

func TestBuildSupplyChainImpactFindingsConsumesRepositoryOnlyServiceCatalogEvidence(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1548", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1548", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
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
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "catalog-1")
	testutil.AssertContainsString(t, got.MissingEvidence, "service/workload catalog anchor missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity from repository-only catalog evidence", got.ServiceIDs)
	}
}

func TestBuildSupplyChainImpactFindingsAttachesDeploymentLaneEvidence(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1492", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-1492", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		platformMaterializationImpactFact("deployment-1", testutil.RepositoryID, "deployment:example-api"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1492"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.DeploymentIDs, "deployment:example-api")
	testutil.AssertContainsString(t, got.EvidencePath, "reducer_platform_materialization")
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "deployment-1")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "runtime deployment evidence not linked to vulnerable package")
	testutil.AssertContainsString(t, got.MissingEvidence, "environment evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	if len(got.Environments) != 0 {
		t.Fatalf("Environments = %#v, want no fabricated environment from deployment lane", got.Environments)
	}
}

func TestBuildSupplyChainImpactFindingsAttachesDeploymentAndWorkloadWithoutServiceCatalog(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0681", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0681", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			"registry.example/api@"+testutil.ImpactSubjectDigest,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			testutil.ImpactSubjectDigest,
			"registry.example/api@"+testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
		testutil.WorkloadIdentityImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0681"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability != "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, want deployed_image", got.RuntimeReachability)
	}
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.Environments, testutil.ImpactEnv)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, cicdrun.CICDRunCorrelationFactKind)
	testutil.AssertNotContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no fabricated service identity", got.ServiceIDs)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsImageOnlyRuntimeHopsMissing(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0599", 8.0),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0599", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			"",
			"registry.example/api@"+testutil.ImpactSubjectDigest,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0599"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability == "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, want image-only evidence to remain undeployed", got.RuntimeReachability)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "repository dependency evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "deployment exposure evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service evidence missing")
}

func TestBuildSupplyChainImpactFindingsDoesNotPromoteAmbiguousImageIdentity(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0600", 8.0),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0600", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			"registry.example/api:latest",
			string(reducercontract.ContainerImageIdentityAmbiguousTag),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0600"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.SubjectDigest != "" {
		t.Fatalf("SubjectDigest = %q, want blank when image identity is ambiguous", got.SubjectDigest)
	}
	testutil.AssertNotContainsString(t, got.EvidencePath, reducercontract.ContainerImageIdentityFactKind)
	testutil.AssertContainsString(t, got.MissingEvidence, "image identity evidence ambiguous")
}

func TestBuildSupplyChainImpactFindingsKeepsStaleServiceEvidenceMissing(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0601", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0601", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-1",
			testutil.RepositoryID,
			testutil.ImpactServiceID,
			testutil.ImpactWorkloadID,
			string(servicecatalog.ServiceCatalogCorrelationStale),
			"stale",
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0601"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	testutil.AssertNotContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog evidence stale")
}

func serviceCatalogCorrelationRepositoryScopeImpactFact(
	factID string,
	repositoryID string,
	outcome string,
	driftStatus string,
	provenanceOnly bool,
) facts.Envelope {
	scopeID := "git-repository-scope:" + repositoryID
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.ServiceCatalogCorrelationFactKind,
		ScopeID:  scopeID,
		Payload: map[string]any{
			"scope_id":        scopeID,
			"outcome":         outcome,
			"drift_status":    driftStatus,
			"provenance_only": provenanceOnly,
		},
	}
}

func platformMaterializationImpactFact(factID string, repositoryID string, deploymentID string) facts.Envelope {
	scopeID := "git-repository-scope:" + repositoryID
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.PlatformMaterializationFactKind,
		ScopeID:  scopeID,
		Payload: map[string]any{
			"scope_id":          scopeID,
			"entity_keys":       []any{deploymentID},
			"related_scope_ids": []any{scopeID},
			"reducer_domain":    "deployment_mapping",
			"canonical_writes":  1,
		},
	}
}
