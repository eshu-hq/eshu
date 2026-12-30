// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// AssertNotContainsString fails the test when values contains wantMissing.
func AssertNotContainsString(t *testing.T, values []string, wantMissing string) {
	t.Helper()
	if slices.Contains(values, wantMissing) {
		t.Fatalf("%#v unexpectedly contains %q", values, wantMissing)
	}
}

// Branch3TestFindingFacts builds the fixture common to the branch-3
// over-promotion tests: a finding that resolves SubjectDigest and ImageRef
// through SBOM/image evidence (so RuntimeReachability promotion is even
// possible), a workload identity anchor (the operational anchor branch 3
// requires), and a deployment fact whose own digest/image-ref deliberately
// disagree with the finding's -- so the deployment can only be considered a
// match via branch 3 (repository + environment + operational anchor), never
// via digest or image-ref identity equality.
func Branch3TestFindingFacts(cveID string, deployment facts.Envelope) []facts.Envelope {
	return []facts.Envelope{
		VulnerabilityCVEFact("cve-1", cveID, 9.1),
		VulnerabilityAffectedPackageFact("affected-1", cveID, PackageID, "npm", "example", "1.2.3", "1.3.0"),
		PackageConsumptionFactWithChain("consume-1", PackageID, RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		SBOMComponentImpactFact("component-1", "doc-1", ImpactPURL),
		SBOMAttachmentImpactFact("attachment-1", "doc-1", ImpactSubjectDigest),
		ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			ImpactSubjectDigest,
			RepositoryID,
			"registry.example/api@"+ImpactSubjectDigest,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
		WorkloadIdentityImpactFact("workload-1", RepositoryID, ImpactWorkloadID),
		deployment,
	}
}

// Branch3TestFindingFactsWithDeployments is branch3TestFindingFacts for the
// multi-deployment case, where several correlations report the SAME environment
// with different evidence states.
func Branch3TestFindingFactsWithDeployments(cveID string, deployments ...facts.Envelope) []facts.Envelope {
	base := Branch3TestFindingFacts(cveID, deployments[0])
	return append(base, deployments[1:]...)
}

// CICDRunCorrelationImpactFact builds a CI/CD run correlation fact for one run.
func CICDRunCorrelationImpactFact(
	factID string,
	artifactDigest string,
	imageRef string,
	repositoryID string,
	environment string,
	outcome string,
) facts.Envelope {
	return facts.Envelope{
		FactID: factID,
		// Literal pinned to cicdrun.CICDRunCorrelationFactKind by
		// TestLiteralPinsMatchOwnerConstants; this package may not import
		// the cicdrun handler package.
		FactKind: "reducer_ci_cd_run_correlation",
		Payload: map[string]any{
			"artifact_digest":  artifactDigest,
			"image_ref":        imageRef,
			"repository_id":    repositoryID,
			"environment":      environment,
			"outcome":          outcome,
			"canonical_target": "container_image",
			"canonical_writes": 1,
		},
	}
}

// CICDRunCorrelationImpactFactWithEvidence extends
// [CICDRunCorrelationImpactFact] with an explicit environment_evidence
// value, the #5425 corroboration signal #5426 reads. It never mutates the
// existing helper's signature so every pre-#5426 caller keeps compiling
// unchanged.
func CICDRunCorrelationImpactFactWithEvidence(
	factID string,
	artifactDigest string,
	imageRef string,
	repositoryID string,
	environment string,
	outcome string,
	environmentEvidence string,
) facts.Envelope {
	envelope := CICDRunCorrelationImpactFact(factID, artifactDigest, imageRef, repositoryID, environment, outcome)
	envelope.Payload["environment_evidence"] = environmentEvidence
	return envelope
}

// ContainerImageIdentityImpactFactWithOutcome builds a container image identity fact with the given match outcome.
func ContainerImageIdentityImpactFactWithOutcome(
	factID string,
	digest string,
	repositoryID string,
	imageRef string,
	outcome string,
) facts.Envelope {
	envelope := ContainerImageIdentityImpactFact(factID, digest, repositoryID)
	envelope.Payload["image_ref"] = imageRef
	envelope.Payload["outcome"] = outcome
	if outcome == string(reducercontract.ContainerImageIdentityAmbiguousTag) || outcome == string(reducercontract.ContainerImageIdentityStaleTag) {
		envelope.Payload["canonical_writes"] = 0
	}
	return envelope
}

// DerivedPartitionAdvisory builds the advisory envelopes of one derived-scan partition fixture.
func DerivedPartitionAdvisory(id, scope, fixedVersion string) []facts.Envelope {
	cve := VulnerabilityCVEFactWithProvenance(
		"cve-"+id, "CVE-2026-9299", "debian", "DSA-2026-9299", 7.5, "", "HIGH", "2026-10-28T00:00:00Z",
	)
	affected := WithDistroLine(VulnerabilityAffectedPackageFactWithSource(
		"affected-"+id, "CVE-2026-9299", "debian", "DSA-2026-9299",
		"pkg:deb/debian/openssl", "deb", "openssl", "3.0.11-1~deb12u2", fixedVersion,
	), "debian-12")
	for _, envelope := range []*facts.Envelope{&cve, &affected} {
		envelope.ScopeID = scope
		envelope.GenerationID = "generation-" + id
	}
	return []facts.Envelope{cve, affected}
}

// DerivedPartitionScan builds the scan envelopes of one derived-scan partition fixture.
func DerivedPartitionScan(id, target, generation, digest, version string) []facts.Envelope {
	osPackage := OSPackageFact("os-"+id, target, map[string]any{
		"distro":                 "debian",
		"distro_version":         "12",
		"package_manager":        "dpkg",
		"name":                   "openssl",
		"arch":                   "amd64",
		"repository_class":       "vendor",
		"vendor_advisory_source": "debian",
		"installed_version_raw":  version,
		"purl":                   "pkg:deb/debian/openssl@" + version + "?arch=amd64&distro=debian-12",
	})
	osPackage.GenerationID = generation
	osPackage.SourceRef.SourceRecordID = target
	analysis := ScannerWorkerAnalysisFact(target, generation, digest, "registry.example/app@"+digest)
	analysis.SourceRef.SourceRecordID = target
	return []facts.Envelope{osPackage, analysis}
}

// ImpactEnv is the canonical environment name for runtime correlation fixtures.
const ImpactEnv = "prod"

// ImpactOtherDigest is a digest distinct from [ImpactSubjectDigest] for negative joins.
const ImpactOtherDigest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

// ImpactOtherImageRef is an image reference carrying [ImpactOtherDigest].
const ImpactOtherImageRef = "registry.example/api@sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

// ImpactServiceID is the canonical service identity for runtime correlation fixtures.
const ImpactServiceID = "service:example-api"

// ImpactWorkloadID is the canonical workload identity for runtime correlation fixtures.
const ImpactWorkloadID = "workload:example-api"

// SSMHostPlatformImpactFact builds an aws_ssm_host_platform envelope for one
// EC2 managed node: the host identity an AMI-baked SBOM attachment resolves
// against when no container image identity names the subject.
func SSMHostPlatformImpactFact(factID, instanceID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: cloud.SSMHostPlatformFactKind,
		Payload: map[string]any{
			"partition":     "aws",
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"instance_id":   instanceID,
			"resource_type": "AWS::EC2::Instance",
			"source_type":   "ssm_inventory",
		},
	}
}

// ScannerAnalysisImageDigest is a syntactically valid sha256 digest (64
// lowercase hex characters) standing in for a real scanner_worker.analysis
// ImageDigest. It is deliberately nothing like any os_package ScopeID used in
// this file, so a test asserting SubjectDigest equals this value (and never
// equals a ScopeID) cannot pass by accident.
const ScannerAnalysisImageDigest = "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"

// ScannerWorkerAnalysisFact builds a scanner_worker.analysis fixture carrying
// a ScopeID/GenerationID matching a sibling os_package fact, so
// classifySupplyChainImpactPackage's ScopeID+GenerationID join
// (supplychainmodel.ScopeGenerationKey) resolves the os_package's real image
// digest/reference from this fact instead of the os_package's own ScopeID.
func ScannerWorkerAnalysisFact(scopeID, generationID, imageDigest, imageReference string) facts.Envelope {
	return facts.Envelope{
		FactID:       "scanner-analysis:" + scopeID + ":" + generationID,
		FactKind:     facts.ScannerWorkerAnalysisFactKind,
		ScopeID:      scopeID,
		GenerationID: generationID,
		Payload: map[string]any{
			"analyzer":            "os-package",
			"target_kind":         "container_image",
			"target_locator_hash": "hash-" + scopeID,
			"analysis_status":     "completed",
			"coverage_status":     "scanned",
			"result_count":        1,
			"fact_count":          1,
			"image_reference":     imageReference,
			"image_digest":        imageDigest,
			"evidence_source":     "registry",
			"extraction_reason":   "scheduled_scan",
		},
	}
}

// ServiceCatalogCorrelationImpactFact builds a service-catalog correlation fact linking a service to its repository.
func ServiceCatalogCorrelationImpactFact(
	factID string,
	repositoryID string,
	serviceID string,
	workloadID string,
	outcome string,
	driftStatus string,
	provenanceOnly bool,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.ServiceCatalogCorrelationFactKind,
		Payload: map[string]any{
			"repository_id":     repositoryID,
			"service_id":        serviceID,
			"workload_id":       workloadID,
			"entity_ref":        "api:default/example-api",
			"owner_ref":         "team:default/platform",
			"outcome":           outcome,
			"drift_status":      driftStatus,
			"provenance_only":   provenanceOnly,
			"evidence_fact_ids": []any{strings.TrimPrefix(factID, "catalog-")},
		},
	}
}

// WorkloadIdentityImpactFact builds a workload identity fact for one repository-scoped workload.
func WorkloadIdentityImpactFact(factID string, repositoryID string, workloadID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.WorkloadIdentityFactKind,
		ScopeID:  repositoryID,
		Payload: map[string]any{
			"scope_id":    repositoryID,
			"entity_keys": []any{workloadID},
		},
	}
}

// WorkloadIdentityRepositoryScopeImpactFact builds a repository-scoped workload identity fact.
func WorkloadIdentityRepositoryScopeImpactFact(factID string, repositoryID string, workloadID string) facts.Envelope {
	scopeID := scope.GitRepositoryScopePrefix + repositoryID
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.WorkloadIdentityFactKind,
		ScopeID:  scopeID,
		Payload: map[string]any{
			"scope_id":          scopeID,
			"related_scope_ids": []any{scopeID},
			"entity_keys":       []any{workloadID},
		},
	}
}
