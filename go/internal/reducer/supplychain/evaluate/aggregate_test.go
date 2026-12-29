// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestEvaluateSupplyChainSuppressionEnvironmentScopeKeepsMultiEnvironmentAggregateVisible(t *testing.T) {
	t.Parallel()

	const digest = "sha256:multi-environment-aggregate"
	finding := scfinding.SupplyChainImpactFinding{
		CVEID:         "CVE-2026-5466",
		PackageID:     "pkg:npm/example",
		RepositoryID:  "repo://example/api",
		SubjectDigest: digest,
	}
	finalizeSupplyChainImpactFinding(&finding, SupplyChainImpactIndex{
		deployments: []supplychainmodel.DeploymentContext{
			{
				FactID:              "deployment:stage",
				ArtifactDigest:      digest,
				RepositoryID:        finding.RepositoryID,
				Environment:         "stage",
				EnvironmentEvidence: scfinding.SupplyChainEnvironmentEvidenceDeployEvent,
				Outcome:             string(cicdrun.CICDRunCorrelationExact),
			},
			{
				FactID:              "deployment:prod",
				ArtifactDigest:      digest,
				RepositoryID:        finding.RepositoryID,
				Environment:         "prod",
				EnvironmentEvidence: scfinding.SupplyChainEnvironmentEvidenceDeployEvent,
				Outcome:             string(cicdrun.CICDRunCorrelationExact),
			},
		},
	})
	if got, want := len(finding.Environments), 2; got != want {
		t.Fatalf("len(Environments) = %d, want %d after production finalization", got, want)
	}

	decision := suppress.EvaluateSupplyChainSuppression(finding, []suppress.VulnerabilitySuppression{{
		SuppressionID: "suppression-stage-only",
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
		AuthoredAt:    time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC),
		Scope: suppress.VulnerabilitySuppressionScope{
			CVEID:         finding.CVEID,
			SubjectDigest: digest,
			Environment:   "stage",
		},
	}}, time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC))

	if suppress.SupplyChainSuppressionStateIsHidden(decision.State) {
		t.Fatalf("State = %q, want visible: one stage predicate cannot hide a prod+stage aggregate", decision.State)
	}
	if decision.State != suppress.SupplyChainSuppressionStateScopeMismatch {
		t.Fatalf("State = %q, want %q for ambiguous aggregate", decision.State, suppress.SupplyChainSuppressionStateScopeMismatch)
	}
}

func TestEvaluateSupplyChainSuppressionAmbiguousEnvironmentReasonPreservesVerifiedPair(t *testing.T) {
	t.Parallel()

	finding := scfinding.SupplyChainImpactFinding{
		CVEID:         "CVE-2026-5466",
		SubjectDigest: "sha256:verified-pair-multi-environment",
		Environments:  []string{"prod", "stage"},
		WorkloadIDs:   []string{"workload-a"},
		ServiceIDs:    []string{"service-a"},
		ServiceWorkloadPairs: []scfinding.SupplyChainServiceWorkloadPair{{
			ServiceID:  "service-a",
			WorkloadID: "workload-a",
		}},
	}
	decision := suppress.EvaluateSupplyChainSuppression(finding, []suppress.VulnerabilitySuppression{{
		SuppressionID: "suppression-verified-pair",
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
		AuthoredAt:    time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC),
		Scope: suppress.VulnerabilitySuppressionScope{
			CVEID:         finding.CVEID,
			SubjectDigest: finding.SubjectDigest,
			Environment:   "stage",
			WorkloadID:    "workload-a",
			ServiceID:     "service-a",
		},
	}}, time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC))

	if !strings.Contains(decision.Reason, "environment") {
		t.Fatalf("Reason = %q, want environment ambiguity", decision.Reason)
	}
	if strings.Contains(decision.Reason, "no verified co-occurrence") {
		t.Fatalf("Reason = %q, must not reject the verified workload/service pair", decision.Reason)
	}
}

func TestEvaluateSupplyChainSuppressionDeploymentContextDoesNotCrossVulnerabilityIdentity(t *testing.T) {
	t.Parallel()

	findings := []scfinding.SupplyChainImpactFinding{
		{CVEID: "CVE-2026-54661", Environments: []string{"prod"}},
		{CVEID: "CVE-2026-54662", Environments: []string{"prod"}},
	}
	suppressions := []suppress.VulnerabilitySuppression{{
		SuppressionID: "suppression-other-cve",
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
		AuthoredAt:    time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC),
		Scope: suppress.VulnerabilitySuppressionScope{
			CVEID:       "CVE-2026-54661",
			Environment: "prod",
		},
	}}
	now := time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC)
	for i := range findings {
		findings[i].Suppression = suppress.EvaluateSupplyChainSuppression(findings[i], suppressions, now)
	}

	if findings[0].Suppression.State != suppress.SupplyChainSuppressionStateNotAffected {
		t.Fatalf("CVE-A State = %q, want %q", findings[0].Suppression.State, suppress.SupplyChainSuppressionStateNotAffected)
	}
	if findings[1].Suppression.State != suppress.SupplyChainSuppressionStateActive {
		t.Fatalf("CVE-B State = %q, want %q for a different vulnerability identity", findings[1].Suppression.State, suppress.SupplyChainSuppressionStateActive)
	}
	if findings[1].Suppression.SuppressionID != "" {
		t.Fatalf("CVE-B SuppressionID = %q, want empty for a different vulnerability identity", findings[1].Suppression.SuppressionID)
	}
}

func TestEvaluateSupplyChainSuppressionSingleDeploymentDimensionRequiresSingletonEvidence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		finding scfinding.SupplyChainImpactFinding
		scope   suppress.VulnerabilitySuppressionScope
	}{
		{
			name:    "workload",
			finding: scfinding.SupplyChainImpactFinding{WorkloadIDs: []string{"workload-a", "workload-b"}},
			scope:   suppress.VulnerabilitySuppressionScope{WorkloadID: "workload-a"},
		},
		{
			name:    "service",
			finding: scfinding.SupplyChainImpactFinding{ServiceIDs: []string{"service-a", "service-b"}},
			scope:   suppress.VulnerabilitySuppressionScope{ServiceID: "service-a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			finding := tt.finding
			finding.CVEID = "CVE-2026-5466"
			finding.SubjectDigest = "sha256:multi-context-aggregate"
			tt.scope.CVEID = finding.CVEID
			tt.scope.SubjectDigest = finding.SubjectDigest

			decision := suppress.EvaluateSupplyChainSuppression(finding, []suppress.VulnerabilitySuppression{{
				SuppressionID: "suppression-" + tt.name,
				Source:        chain.VulnerabilitySuppressionSourcePolicy,
				Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
				AuthoredAt:    time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC),
				Scope:         tt.scope,
			}}, time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC))

			if suppress.SupplyChainSuppressionStateIsHidden(decision.State) {
				t.Fatalf("State = %q, want visible for multi-%s aggregate", decision.State, tt.name)
			}
		})
	}
}
