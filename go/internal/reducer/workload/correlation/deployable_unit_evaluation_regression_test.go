// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"testing"

	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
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

func TestDeployableUnitCorrelationHandlerWritesAdmittedAndAbstainsZeroWrites(t *testing.T) {
	t.Parallel()

	t.Run("positive_admitted_writes_edge", func(t *testing.T) {
		t.Parallel()

		edgeWriter := &recordingDeployableUnitEdgeWriter{}
		decisionWriter := &recordingAdmissionDecisionWriter{}
		handler := DeployableUnitCorrelationHandler{
			FactLoader: &stubDeployableUnitFactLoader{
				envelopes: deployableUnitCorrelationEnvelopes(
					"repo-edge-api",
					"edge-api",
					[]map[string]any{
						{
							"repo_id":       "repo-edge-api",
							"language":      "dockerfile",
							"relative_path": "Dockerfile",
							"parsed_file_data": map[string]any{
								"dockerfile_stages": []any{
									map[string]any{"name": "runtime"},
								},
							},
						},
					},
				),
			},
			ResolvedLoader: &stubDeployableUnitResolvedLoader{
				resolved: []relationships.ResolvedRelationship{
					{
						SourceRepoID:     "repo-deployments",
						TargetRepoID:     "repo-edge-api",
						RelationshipType: relationships.RelDeploysFrom,
						Confidence:       0.94,
						Details: map[string]any{
							"evidence_kinds": []string{
								string(relationships.EvidenceKindArgoCDAppSource),
							},
						},
					},
				},
			},
			EdgeWriter:              edgeWriter,
			AdmissionDecisionWriter: decisionWriter,
		}

		res, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Status = %q, want succeeded", res.Status)
		}
		if res.CanonicalWrites != 1 {
			t.Fatalf("CanonicalWrites = %d, want 1", res.CanonicalWrites)
		}
		if len(edgeWriter.writeCalls) != 1 || len(edgeWriter.writeCalls[0].rows) != 1 {
			t.Fatalf("edge writeCalls = %+v, want 1 call with 1 admitted edge row", edgeWriter.writeCalls)
		}
		row := edgeWriter.writeCalls[0].rows[0]
		if got, _ := row.Payload["admission_state"].(string); got != string(correlationmodel.CandidateStateAdmitted) {
			t.Fatalf("written edge admission_state = %q, want admitted", got)
		}
		if got, _ := row.Payload["relationship_type"].(string); got != "CORRELATES_DEPLOYABLE_UNIT" {
			t.Fatalf("written edge relationship_type = %q, want CORRELATES_DEPLOYABLE_UNIT", got)
		}
		if len(decisionWriter.calls) != 1 || len(decisionWriter.calls[0].decisions) != 1 {
			t.Fatalf("decision writes = %+v, want 1 recorded decision", decisionWriter.calls)
		}
	})

	t.Run("ambiguous_multi_unit_repo_writes_zero_edges_via_handle", func(t *testing.T) {
		t.Parallel()

		edgeWriter := &recordingDeployableUnitEdgeWriter{}
		decisionWriter := &recordingAdmissionDecisionWriter{}
		handler := DeployableUnitCorrelationHandler{
			FactLoader: &stubDeployableUnitFactLoader{
				envelopes: deployableUnitCorrelationEnvelopes(
					"repo-monorepo",
					"monorepo",
					[]map[string]any{
						{
							"repo_id":       "repo-monorepo",
							"language":      "dockerfile",
							"relative_path": "services/api/Dockerfile",
							"parsed_file_data": map[string]any{
								"dockerfile_stages": []any{
									map[string]any{"name": "runtime"},
								},
							},
						},
						{
							"repo_id":       "repo-monorepo",
							"language":      "dockerfile",
							"relative_path": "services/worker/Dockerfile",
							"parsed_file_data": map[string]any{
								"dockerfile_stages": []any{
									map[string]any{"name": "runtime"},
								},
							},
						},
					},
				),
			},
			ResolvedLoader: &stubDeployableUnitResolvedLoader{
				resolved: []relationships.ResolvedRelationship{
					{
						SourceRepoID:     "repo-deployments",
						TargetRepoID:     "repo-monorepo",
						RelationshipType: relationships.RelDeploysFrom,
						Confidence:       0.94,
						Details: map[string]any{
							"evidence_kinds": []string{
								string(relationships.EvidenceKindArgoCDAppSource),
							},
						},
					},
				},
			},
			EdgeWriter:              edgeWriter,
			AdmissionDecisionWriter: decisionWriter,
		}

		res, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-monorepo"))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Status = %q, want succeeded", res.Status)
		}
		if res.CanonicalWrites != 0 {
			t.Fatalf("CanonicalWrites = %d, want 0", res.CanonicalWrites)
		}
		if len(edgeWriter.writeCalls) != 0 {
			t.Fatalf("edge writeCalls = %d, want 0 when multi-unit candidates are not admitted", len(edgeWriter.writeCalls))
		}
	})

	t.Run("ambiguous_competing_candidates_write_zero_edges", func(t *testing.T) {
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

		rows, evaluation, _, err := ExtractDeployableUnitCorrelationRows(intent, candidates, nil, nil)
		if err != nil {
			t.Fatalf("ExtractDeployableUnitCorrelationRows() error = %v", err)
		}
		if len(evaluation.Results) != 2 {
			t.Fatalf("len(evaluation.Results) = %d, want 2", len(evaluation.Results))
		}
		for _, r := range evaluation.Results {
			if r.Candidate.State != correlationmodel.CandidateStateAmbiguous {
				t.Fatalf("competing candidate %q state = %q, want ambiguous", r.Candidate.ID, r.Candidate.State)
			}
		}

		edgeWriter := &recordingDeployableUnitEdgeWriter{}
		handler := DeployableUnitCorrelationHandler{
			EdgeWriter: edgeWriter,
		}
		canonicalWrites, err := handler.materializeDeployableUnitEdges(context.Background(), rows)
		if err != nil {
			t.Fatalf("materializeDeployableUnitEdges() error = %v", err)
		}
		if canonicalWrites != 0 {
			t.Fatalf("canonicalWrites = %d, want 0 on ambiguous competing candidates", canonicalWrites)
		}
		if len(edgeWriter.writeCalls) != 0 {
			t.Fatalf("edge writeCalls = %d, want 0 on ambiguous competing candidates", len(edgeWriter.writeCalls))
		}
		if len(edgeWriter.retractCalls) != 1 {
			t.Fatalf("edge retractCalls = %d, want 1", len(edgeWriter.retractCalls))
		}
	})
}
