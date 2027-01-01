// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"strings"
	"testing"

	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	admissiondecision "github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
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

func TestEvaluateDeployableUnitCandidatesCrossPackEqualConfidenceTieRewritesIntents(t *testing.T) {
	t.Parallel()

	intent := deployableUnitIntent("repo:repo-cross")
	candidates := []workload.WorkloadCandidate{
		{
			RepoID:           "repo-cross",
			RepoName:         "service-cross",
			WorkloadName:     "service-cross",
			DeploymentRepoID: "repo-deploy-a",
			Confidence:       0.95,
			Provenance:       []string{"dockerfile_runtime"},
		},
		{
			RepoID:           "repo-cross",
			RepoName:         "service-cross",
			WorkloadName:     "service-cross",
			DeploymentRepoID: "repo-deploy-b",
			Confidence:       0.95,
			Provenance:       []string{"docker_compose_runtime"},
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
			t.Fatalf("cross-pack tied candidate (%s) state = %q, want %q", res.RulePack, res.Candidate.State, correlationmodel.CandidateStateAmbiguous)
		}
		if len(res.CompetingWith) == 0 {
			t.Fatalf("cross-pack tied candidate (%s) CompetingWith is empty, want peer decision ID", res.RulePack)
		}
		var sawDecision bool
		for _, in := range res.Intents {
			if in.Kind == evaluator.IntentAdmissionDecision {
				sawDecision = true
				if in.State != correlationmodel.CandidateStateAmbiguous {
					t.Fatalf("cross-pack tied candidate (%s) admission_decision intent state = %q, want %q", res.RulePack, in.State, correlationmodel.CandidateStateAmbiguous)
				}
				if in.Label != string(correlationmodel.CandidateStateAmbiguous) {
					t.Fatalf("cross-pack tied candidate (%s) admission_decision intent label = %q, want %q", res.RulePack, in.Label, correlationmodel.CandidateStateAmbiguous)
				}
				if got := in.Properties["reason"]; got != evaluator.ReasonTiedConfidence {
					t.Fatalf("cross-pack tied candidate (%s) admission_decision reason = %q, want %q", res.RulePack, got, evaluator.ReasonTiedConfidence)
				}
				if got := in.Properties["competing_with"]; got == "" {
					t.Fatalf("cross-pack tied candidate (%s) admission_decision missing competing_with property", res.RulePack)
				}
				continue
			}
			t.Fatalf("cross-pack tied candidate (%s) retained unexpected derive intent %+v", res.RulePack, in)
		}
		if !sawDecision {
			t.Fatalf("cross-pack tied candidate (%s) missing admission_decision intent", res.RulePack)
		}
	}
}

func TestEvaluateDeployableUnitCandidatesCrossPackRankedTieRewritesLoserIntents(t *testing.T) {
	t.Parallel()

	intent := deployableUnitIntent("repo:repo-cross-ranked")
	candidates := []workload.WorkloadCandidate{
		{
			RepoID:           "repo-cross-ranked",
			RepoName:         "service-cross",
			WorkloadName:     "service-cross",
			DeploymentRepoID: "repo-deploy-a",
			Confidence:       0.96,
			Provenance:       []string{"dockerfile_runtime"},
		},
		{
			RepoID:           "repo-cross-ranked",
			RepoName:         "service-cross",
			WorkloadName:     "service-cross",
			DeploymentRepoID: "repo-deploy-b",
			Confidence:       0.92,
			Provenance:       []string{"docker_compose_runtime"},
		},
	}

	evaluation, err := evaluateDeployableUnitCandidates(intent, candidates)
	if err != nil {
		t.Fatalf("evaluateDeployableUnitCandidates() error = %v", err)
	}
	if len(evaluation.Results) != 2 {
		t.Fatalf("len(evaluation.Results) = %d, want 2", len(evaluation.Results))
	}

	var admittedCount, supersededCount int
	for _, res := range evaluation.Results {
		switch res.Candidate.State {
		case correlationmodel.CandidateStateAdmitted:
			admittedCount++
			if res.RulePack != "dockerfile" {
				t.Fatalf("winner RulePack = %q, want dockerfile", res.RulePack)
			}
			var sawDecision, sawEdge bool
			for _, in := range res.Intents {
				switch in.Kind {
				case evaluator.IntentAdmissionDecision:
					sawDecision = true
					if in.State != correlationmodel.CandidateStateAdmitted {
						t.Fatalf("winner admission_decision state = %q, want admitted", in.State)
					}
					if got := in.Properties["reason"]; got != evaluator.ReasonAdmitted {
						t.Fatalf("winner admission_decision reason = %q, want %q", got, evaluator.ReasonAdmitted)
					}
				case evaluator.IntentEdge:
					sawEdge = true
					if in.Label != "CORRELATES_DEPLOYABLE_UNIT" {
						t.Fatalf("winner edge label = %q, want CORRELATES_DEPLOYABLE_UNIT", in.Label)
					}
				}
			}
			if !sawDecision || !sawEdge {
				t.Fatalf("winner intents missing admission_decision (%v) or edge (%v): %+v", sawDecision, sawEdge, res.Intents)
			}
		case correlationmodel.CandidateStateSuperseded:
			supersededCount++
			if res.RulePack != "docker_compose" {
				t.Fatalf("loser RulePack = %q, want docker_compose", res.RulePack)
			}
			if len(res.CompetingWith) == 0 {
				t.Fatalf("outranked loser CompetingWith is empty, want winner decision ID")
			}
			var sawDecision bool
			for _, in := range res.Intents {
				if in.Kind == evaluator.IntentAdmissionDecision {
					sawDecision = true
					if in.State != correlationmodel.CandidateStateSuperseded {
						t.Fatalf("outranked loser admission_decision state = %q, want superseded", in.State)
					}
					if in.Label != string(correlationmodel.CandidateStateSuperseded) {
						t.Fatalf("outranked loser admission_decision label = %q, want superseded", in.Label)
					}
					if got := in.Properties["reason"]; got != evaluator.ReasonOutranked {
						t.Fatalf("outranked loser admission_decision reason = %q, want %q", got, evaluator.ReasonOutranked)
					}
					if got := in.Properties["competing_with"]; got == "" {
						t.Fatalf("outranked loser admission_decision missing competing_with property")
					}
					continue
				}
				t.Fatalf("outranked loser retained unexpected derive intent %+v", in)
			}
			if !sawDecision {
				t.Fatalf("outranked loser missing admission_decision intent")
			}
		default:
			t.Fatalf("unexpected candidate state %q for pack %q", res.Candidate.State, res.RulePack)
		}
	}
	if admittedCount != 1 || supersededCount != 1 {
		t.Fatalf("admittedCount=%d supersededCount=%d, want 1/1", admittedCount, supersededCount)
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

	// Two non-primary Dockerfiles in one monorepo produce distinct unit keys
	// ("api" and "worker"), each bounded to 0.79 (< 0.9 min_confidence) by
	// boundedAmbiguousDeployableUnitConfidence, so Handle suppresses them as
	// low-confidence rejections (not abstain_ambiguous).
	//
	// Competing equal-confidence same-key candidates (>= min_confidence) cannot
	// arise through Handle because workload.ExtractWorkloadCandidates maps each
	// repo_id 1:1 into one WorkloadCandidate, ApplyResolvedDeploymentSources
	// preserves that 1:1 cardinality, and deployableUnitKeys deduplicates unit
	// keys per repo. Explicit abstain_ambiguous zero-write behavior is pinned in
	// the sibling subtest directly at ExtractDeployableUnitCorrelationRows +
	// materializeDeployableUnitEdges + writeDeployableUnitAdmissionDecisions.
	t.Run("low_confidence_multi_unit_repo_suppresses_edges_via_handle", func(t *testing.T) {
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
			t.Fatalf("edge writeCalls = %d, want 0 when multi-unit candidates are rejected for low confidence", len(edgeWriter.writeCalls))
		}
		if !strings.Contains(res.EvidenceSummary, "admitted=0 rejected=2 low_confidence=2") {
			t.Fatalf("EvidenceSummary = %q, want admitted=0 rejected=2 low_confidence=2", res.EvidenceSummary)
		}
		if len(decisionWriter.calls) != 1 || len(decisionWriter.calls[0].decisions) != 2 {
			t.Fatalf("decision writes = %+v, want 1 call with 2 rejected decisions", decisionWriter.calls)
		}
		for _, w := range decisionWriter.calls[0].decisions {
			if w.Decision.State != admissiondecision.AdmissionStateRejected {
				t.Fatalf("decision state = %q, want %q", w.Decision.State, admissiondecision.AdmissionStateRejected)
			}
			if w.Decision.ConfidenceScore != 0.79 {
				t.Fatalf("decision confidence = %v, want 0.79 (bounded multi-unit confidence)", w.Decision.ConfidenceScore)
			}
			if w.Decision.CanonicalWrite.Written {
				t.Fatalf("decision CanonicalWrite.Written = true, want false")
			}
			if !strings.Contains(w.Decision.RecommendedAction.Reason, string(correlationmodel.RejectionReasonLowConfidence)) {
				t.Fatalf("decision reason = %q, want low_confidence", w.Decision.RecommendedAction.Reason)
			}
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
		decisionWriter := &recordingAdmissionDecisionWriter{}
		handler := DeployableUnitCorrelationHandler{
			EdgeWriter:              edgeWriter,
			AdmissionDecisionWriter: decisionWriter,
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
		if err := handler.writeDeployableUnitAdmissionDecisions(context.Background(), intent, evaluation, canonicalWrites); err != nil {
			t.Fatalf("writeDeployableUnitAdmissionDecisions() error = %v", err)
		}
		if len(decisionWriter.calls) != 1 || len(decisionWriter.calls[0].decisions) != 2 {
			t.Fatalf("decision writes = %+v, want 1 call with 2 ambiguous decisions", decisionWriter.calls)
		}
		for _, w := range decisionWriter.calls[0].decisions {
			if w.Decision.State != admissiondecision.AdmissionStateAmbiguous {
				t.Fatalf("decision state = %q, want %q", w.Decision.State, admissiondecision.AdmissionStateAmbiguous)
			}
			if w.Decision.CanonicalWrite.Written {
				t.Fatalf("decision CanonicalWrite.Written = true, want false on ambiguous abstention")
			}
		}
	})
}
