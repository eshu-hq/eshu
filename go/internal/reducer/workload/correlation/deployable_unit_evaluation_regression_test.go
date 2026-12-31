// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"testing"

	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestEvaluateDeployableUnitCandidatesDoesNotDuplicateOrderedRuleNames(t *testing.T) {
	t.Parallel()

	intent := deployableUnitIntent("repo:repo-a", "repo:repo-b")
	candidates := []workload.WorkloadCandidate{
		{
			RepoID:       "repo-a",
			RepoName:     "service-a",
			WorkloadName: "service-a",
			Confidence:   0.95,
			Provenance:   []string{"dockerfile_runtime"},
		},
		{
			RepoID:       "repo-b",
			RepoName:     "service-b",
			WorkloadName: "service-b",
			Confidence:   0.95,
			Provenance:   []string{"dockerfile_runtime"},
		},
	}

	evaluation, err := evaluateDeployableUnitCandidates(intent, candidates)
	if err != nil {
		t.Fatalf("evaluateDeployableUnitCandidates() error = %v", err)
	}

	seen := make(map[string]int, len(evaluation.OrderedRuleNames))
	for _, name := range evaluation.OrderedRuleNames {
		seen[name]++
		if seen[name] > 1 {
			t.Fatalf("OrderedRuleNames contains duplicate rule %q: %v", name, evaluation.OrderedRuleNames)
		}
	}
}

func TestEvaluateDeployableUnitCandidatesAbstainsOnCrossCandidateTie(t *testing.T) {
	t.Parallel()

	intent := deployableUnitIntent("repo:repo-dup")
	candidates := []workload.WorkloadCandidate{
		{
			RepoID:           "repo-dup",
			RepoName:         "service-dup",
			WorkloadName:     "service-dup",
			DeploymentRepoID: "repo-deploy-a",
			Confidence:       0.95,
			Provenance:       []string{"dockerfile_runtime"},
		},
		{
			RepoID:           "repo-dup",
			RepoName:         "service-dup",
			WorkloadName:     "service-dup",
			DeploymentRepoID: "repo-deploy-b",
			Confidence:       0.95,
			Provenance:       []string{"dockerfile_runtime"},
		},
	}

	evaluation, err := evaluateDeployableUnitCandidates(intent, candidates)
	if err != nil {
		t.Fatalf("evaluateDeployableUnitCandidates() error = %v", err)
	}
	if len(evaluation.Results) != 2 {
		t.Fatalf("len(evaluation.Results) = %d, want 2", len(evaluation.Results))
	}
	for _, res := range evaluation.Results {
		if res.Candidate.State != correlationmodel.CandidateStateAmbiguous {
			t.Fatalf("competing candidate %q state = %q, want %q", res.Candidate.ID, res.Candidate.State, correlationmodel.CandidateStateAmbiguous)
		}
	}
}

func TestExtractDeployableUnitCorrelationRowsRecordsActualRulePackNotEvidenceTypeGuess(t *testing.T) {
	t.Parallel()

	intent := deployableUnitIntent("repo:repo-compose-jenkins")
	candidates := []workload.WorkloadCandidate{
		{
			RepoID:       "repo-compose-jenkins",
			RepoName:     "compose-jenkins",
			WorkloadName: "compose-jenkins",
			Confidence:   0.92,
			Provenance:   []string{"docker_compose_runtime", "jenkins_pipeline"},
		},
	}
	resolved := []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-compose-jenkins",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.92,
		},
	}

	wantPack := deployableUnitRulePack(candidates[0]).Name
	rows, _, _, err := ExtractDeployableUnitCorrelationRows(intent, candidates, resolved, nil)
	if err != nil {
		t.Fatalf("ExtractDeployableUnitCorrelationRows() error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if got, _ := rows[0].Payload["rule_pack"].(string); got != wantPack {
		t.Fatalf("row rule_pack = %q, want %q (actual evaluated pack)", got, wantPack)
	}
}

func TestDeployableUnitFallbackPackRejectsCandidateWithoutRequiredEvidence(t *testing.T) {
	t.Parallel()

	candidate := workload.WorkloadCandidate{
		RepoID:       "repo-untyped",
		RepoName:     "untyped-repo",
		WorkloadName: "untyped-repo",
		Confidence:   0.95,
		Provenance:   []string{"unknown_signal"},
	}

	pack := deployableUnitRulePack(candidate)
	if len(pack.RequiredEvidence) == 0 {
		t.Fatalf("fallback pack %q has empty RequiredEvidence, want explicit structural requirements", pack.Name)
	}

	evaluation, err := evaluateDeployableUnitCandidates(deployableUnitIntent("repo:repo-untyped"), []workload.WorkloadCandidate{candidate})
	if err != nil {
		t.Fatalf("evaluateDeployableUnitCandidates() error = %v", err)
	}
	if len(evaluation.Results) != 1 {
		t.Fatalf("len(evaluation.Results) = %d, want 1", len(evaluation.Results))
	}
	if evaluation.Results[0].Candidate.State == correlationmodel.CandidateStateAdmitted {
		t.Fatalf("fallback candidate without runtime resource evidence was admitted, want rejected")
	}
}
