// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestCorrelationFactBuilders(t *testing.T) {
	t.Parallel()

	imageRef := "registry.example/api@" + ImpactSubjectDigest
	mustEnvelope(t, "CICDRunCorrelationImpactFact",
		CICDRunCorrelationImpactFact("cicd-1", ImpactSubjectDigest, imageRef, RepositoryID, ImpactEnv, "matched"), "cicd-1")
	mustEnvelope(t, "CICDRunCorrelationImpactFactWithEvidence",
		CICDRunCorrelationImpactFactWithEvidence("cicd-2", ImpactSubjectDigest, imageRef, RepositoryID, ImpactEnv, "matched", "run"), "cicd-2")
	mustEnvelope(t, "ContainerImageIdentityImpactFactWithOutcome",
		ContainerImageIdentityImpactFactWithOutcome("img-1", ImpactSubjectDigest, RepositoryID, imageRef, "matched"), "img-1")
	mustEnvelope(t, "WorkloadIdentityImpactFact",
		WorkloadIdentityImpactFact("wi-1", RepositoryID, ImpactWorkloadID), "wi-1")
	mustEnvelope(t, "WorkloadIdentityRepositoryScopeImpactFact",
		WorkloadIdentityRepositoryScopeImpactFact("wi-2", RepositoryID, ImpactWorkloadID), "wi-2")
	mustEnvelope(t, "ServiceCatalogCorrelationImpactFact",
		ServiceCatalogCorrelationImpactFact("svc-1", RepositoryID, ImpactServiceID, ImpactWorkloadID, "matched", "in_sync", false), "svc-1")
	mustEnvelope(t, "SSMHostPlatformImpactFact",
		SSMHostPlatformImpactFact("ssm-1", "i-0123456789abcdef0"), "ssm-1")
	scan := ScannerWorkerAnalysisFact("scope-1", "gen-1", ScannerAnalysisImageDigest, "registry.example/api:v1")
	if scan.FactKind == "" || len(scan.Payload) == 0 {
		t.Fatalf("scanner analysis envelope incomplete: %+v", scan)
	}

	deployment := facts.Envelope{FactID: "dep-1", FactKind: "test.deployment"}
	branch := Branch3TestFindingFacts("CVE-2026-0001", deployment)
	if len(branch) == 0 {
		t.Fatal("Branch3TestFindingFacts returned no envelopes")
	}
	branchMany := Branch3TestFindingFactsWithDeployments("CVE-2026-0001", deployment, deployment)
	if len(branchMany) < len(branch) {
		t.Fatalf("WithDeployments = %d envelopes, want at least the single-deployment %d", len(branchMany), len(branch))
	}

	advisory := DerivedPartitionAdvisory("adv-1", "scope-1", "1.3.0")
	if len(advisory) == 0 {
		t.Fatal("DerivedPartitionAdvisory returned no envelopes")
	}
	scanPart := DerivedPartitionScan("scan-1", "target-1", "gen-1", ImpactSubjectDigest, "1.2.3")
	if len(scanPart) == 0 {
		t.Fatal("DerivedPartitionScan returned no envelopes")
	}
}
