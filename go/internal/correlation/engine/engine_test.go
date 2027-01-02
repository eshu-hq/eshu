// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/admission"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

func TestEvaluateRejectsInvalidPack(t *testing.T) {
	t.Parallel()

	if _, err := Evaluate(pack.Pack{}, nil); err == nil {
		t.Fatal("Evaluate(empty pack) error = nil, want validation error")
	}
}

func TestEvaluateOrdersDeclarativeRulesDeterministically(t *testing.T) {
	t.Parallel()

	p := rules.DockerfileRulePack()
	evaluation, err := Evaluate(p, nil)
	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}
	want := make([]string, 0, len(p.Rules))
	for _, r := range p.Rules {
		want = append(want, r.Name)
	}
	if !slices.Equal(evaluation.OrderedRuleNames, want) {
		t.Fatalf("OrderedRuleNames = %v, want %v", evaluation.OrderedRuleNames, want)
	}
}

func TestEvaluatePreservesLowConfidenceRejectionReason(t *testing.T) {
	t.Parallel()

	p := rules.DockerfileRulePack()
	evaluation, err := Evaluate(p, []model.Candidate{
		{
			ID:             "candidate-1",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.42,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.42},
				{ID: "ev-df", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.42},
			},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}

	got := evaluation.Results[0].Candidate
	if got.State != model.CandidateStateRejected {
		t.Fatalf("State = %q, want %q", got.State, model.CandidateStateRejected)
	}
	if !slices.Equal(got.RejectionReasons, []model.RejectionReason{model.RejectionReasonLowConfidence}) {
		t.Fatalf("RejectionReasons = %#v, want [%q]", got.RejectionReasons, model.RejectionReasonLowConfidence)
	}
}

func TestEvaluatePreservesStructuralMismatchRejectionReason(t *testing.T) {
	t.Parallel()

	p := rules.DockerfileRulePack()
	candidate := model.Candidate{
		ID:             "candidate-1",
		Kind:           "deployable_unit",
		CorrelationKey: "sample-service",
		Confidence:     0.95,
		State:          model.CandidateStateProvisional,
		Evidence: []model.EvidenceAtom{
			{
				ID:           "ev-1",
				SourceSystem: "git",
				EvidenceType: "dockerfile",
				ScopeID:      "repo:sample-service",
				Key:          "repository",
				Value:        "sample-service",
				Confidence:   0.95,
			},
		},
	}

	evaluation, err := Evaluate(p, []model.Candidate{candidate})
	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}

	got := evaluation.Results[0].Candidate
	if got.State != model.CandidateStateRejected {
		t.Fatalf("State = %q, want %q", got.State, model.CandidateStateRejected)
	}
	if !slices.Equal(got.RejectionReasons, []model.RejectionReason{model.RejectionReasonStructuralMismatch}) {
		t.Fatalf("RejectionReasons = %#v, want [%q]", got.RejectionReasons, model.RejectionReasonStructuralMismatch)
	}
}

func TestEvaluateAccumulatesAllFailedAdmissionReasonsInStableOrder(t *testing.T) {
	t.Parallel()

	p := rules.DockerfileRulePack()
	candidate := model.Candidate{
		ID:             "candidate-1",
		Kind:           "deployable_unit",
		CorrelationKey: "sample-service",
		Confidence:     0.42,
		State:          model.CandidateStateProvisional,
		Evidence: []model.EvidenceAtom{
			{
				ID:           "ev-1",
				SourceSystem: "git",
				EvidenceType: "dockerfile",
				ScopeID:      "repo:sample-service",
				Key:          "repository",
				Value:        "sample-service",
				Confidence:   0.42,
			},
		},
	}

	evaluation, err := Evaluate(p, []model.Candidate{candidate})
	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}

	want := []model.RejectionReason{
		model.RejectionReasonLowConfidence,
		model.RejectionReasonStructuralMismatch,
	}
	if !slices.Equal(evaluation.Results[0].Candidate.RejectionReasons, want) {
		t.Fatalf("RejectionReasons = %#v, want %#v", evaluation.Results[0].Candidate.RejectionReasons, want)
	}
}

func TestExtractEvidenceSelectorsPreservesEqualsAlongsideListEmpty(t *testing.T) {
	t.Parallel()

	ecs := "ecs"
	got := extractEvidenceSelectorAlternatives(pack.Predicate{
		Op: pack.PredAllOf,
		Of: []pack.Predicate{
			{Op: pack.PredListEmpty, Over: "left.attributes.attachments"},
			{
				Op:    pack.PredEquals,
				Left:  &pack.Expr{Ref: "left.attributes.evidence_type"},
				Right: &pack.Expr{Literal: &ecs},
			},
		},
	})
	if len(got) != 1 || len(got[0]) != 1 || got[0][0].Field != admission.EvidenceFieldEvidenceType || got[0][0].Value != "ecs" {
		t.Fatalf("extractEvidenceSelectorAlternatives(AllOf(ListEmpty, Equals)) = %+v, want [[{evidence_type ecs}]]", got)
	}

	// An any_of containing a non-evidence predicate imposes no structural requirement.
	unconstrained := extractEvidenceSelectorAlternatives(pack.Predicate{
		Op: pack.PredAnyOf,
		Of: []pack.Predicate{
			{Op: pack.PredIsTrue, Left: &pack.Expr{Ref: "left.attributes.meets_confidence"}},
			{
				Op:    pack.PredEquals,
				Left:  &pack.Expr{Ref: "left.attributes.evidence_type"},
				Right: &pack.Expr{Literal: &ecs},
			},
		},
	})
	if len(unconstrained) != 0 {
		t.Fatalf("extractEvidenceSelectorAlternatives(AnyOf(IsTrue, Equals)) = %+v, want empty", unconstrained)
	}
}

func TestEvaluateSupportsAnyOfEvidenceTypeAlternatives(t *testing.T) {
	t.Parallel()

	p := rules.MultiCloudRuntimeDriftRulePack()
	uidCand := model.Candidate{
		ID:             "cand-uid",
		Kind:           rules.MultiCloudRuntimeDriftPackName,
		CorrelationKey: "gcp:proj:instance:1",
		Confidence:     1.0,
		State:          model.CandidateStateProvisional,
		Evidence: []model.EvidenceAtom{
			{ID: "ev-uid", SourceSystem: "reducer/multi_cloud_runtime_drift", EvidenceType: rules.MultiCloudRuntimeDriftEvidenceType, ScopeID: "gcp:proj", Key: "cloud_resource_uid", Value: "gcp:proj:instance:1", Confidence: 1.0},
		},
	}
	arnCand := model.Candidate{
		ID:             "cand-arn",
		Kind:           rules.AWSCloudRuntimeDriftPackName,
		CorrelationKey: "arn:aws:lambda:us-east-1:123456789012:function:worker",
		Confidence:     1.0,
		State:          model.CandidateStateProvisional,
		Evidence: []model.EvidenceAtom{
			{ID: "ev-arn", SourceSystem: "reducer/aws_cloud_runtime_drift", EvidenceType: "aws_cloud_resource_arn", ScopeID: "aws:123456789012:us-east-1", Key: "arn", Value: "arn:aws:lambda:us-east-1:123456789012:function:worker", Confidence: 1.0},
		},
	}
	badCand := model.Candidate{
		ID:             "cand-bad",
		Kind:           rules.AWSCloudRuntimeDriftPackName,
		CorrelationKey: "arn:aws:lambda:us-east-1:123456789012:function:missing",
		Confidence:     1.0,
		State:          model.CandidateStateProvisional,
		Evidence: []model.EvidenceAtom{
			{ID: "ev-other", SourceSystem: "reducer/aws_cloud_runtime_drift", EvidenceType: "unrelated_evidence", ScopeID: "aws:123456789012:us-east-1", Key: "other", Value: "x", Confidence: 1.0},
		},
	}

	eval, err := Evaluate(p, []model.Candidate{uidCand, arnCand, badCand})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	byID := map[string]model.Candidate{}
	for _, r := range eval.Results {
		byID[r.Candidate.ID] = r.Candidate
	}
	if byID["cand-uid"].State != model.CandidateStateAdmitted {
		t.Fatalf("cand-uid state = %q, want admitted", byID["cand-uid"].State)
	}
	if byID["cand-arn"].State != model.CandidateStateAdmitted {
		t.Fatalf("cand-arn state = %q, want admitted", byID["cand-arn"].State)
	}
	if byID["cand-bad"].State != model.CandidateStateMissingEvidence ||
		!slices.Equal(byID["cand-bad"].RejectionReasons, []model.RejectionReason{model.RejectionReasonStructuralMismatch}) {
		t.Fatalf("cand-bad = (state=%q reasons=%v), want missing_evidence/structural_mismatch", byID["cand-bad"].State, byID["cand-bad"].RejectionReasons)
	}
}

func TestEvaluateDeclarativePackAbstainsOnEqualConfidenceAndExplainsAdmitted(t *testing.T) {
	t.Parallel()

	p := rules.DockerfileRulePack()
	admittedOnly, err := Evaluate(p, []model.Candidate{
		{
			ID:             "cand-1",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.95,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.95},
				{ID: "ev-df", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.95},
			},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate(single) error = %v", err)
	}
	if len(admittedOnly.Results) != 1 {
		t.Fatalf("len(Results) = %d, want 1", len(admittedOnly.Results))
	}
	got := admittedOnly.Results[0]
	if got.Candidate.State != model.CandidateStateAdmitted {
		t.Fatalf("State = %q, want admitted", got.Candidate.State)
	}
	if got.RulePack != "dockerfile" {
		t.Fatalf("RulePack = %q, want dockerfile", got.RulePack)
	}
	if got.Explanation["message"] == "" {
		t.Fatalf("Explanation = %#v, want non-empty explain message", got.Explanation)
	}
	if len(got.Intents) < 2 {
		t.Fatalf("len(Intents) = %d, want edge + admission_decision intents", len(got.Intents))
	}

	// Equal-confidence competing candidates on the same CorrelationKey must abstain as ambiguous.
	tied, err := Evaluate(p, []model.Candidate{
		{
			ID:             "cand-a",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.95,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-a", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.95},
				{ID: "ev-df-a", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.95},
			},
		},
		{
			ID:             "cand-b",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.95,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-b", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.95},
				{ID: "ev-df-b", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.95},
			},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate(tied) error = %v", err)
	}
	for _, r := range tied.Results {
		if r.Candidate.State != model.CandidateStateAmbiguous {
			t.Fatalf("tied candidate %q state = %q, want ambiguous", r.Candidate.ID, r.Candidate.State)
		}
		if len(r.CompetingWith) == 0 {
			t.Fatalf("tied candidate %q CompetingWith = empty, want competing peer", r.Candidate.ID)
		}
		var sawAmbiguousDecision bool
		for _, in := range r.Intents {
			if in.Kind == evaluator.IntentAdmissionDecision {
				if in.State != model.CandidateStateAmbiguous {
					t.Fatalf("tied candidate %q decision intent state = %q, want ambiguous", r.Candidate.ID, in.State)
				}
				sawAmbiguousDecision = true
				continue
			}
			t.Fatalf("tied candidate %q emitted unexpected derive intent %+v", r.Candidate.ID, in)
		}
		if !sawAmbiguousDecision {
			t.Fatalf("tied candidate %q missing ambiguous admission_decision intent", r.Candidate.ID)
		}
	}

	// Strictly higher confidence wins and supersedes the lower-confidence peer,
	// emitting an admitted admission_decision intent plus the pack's derive intent.
	ranked, err := Evaluate(p, []model.Candidate{
		{
			ID:             "cand-low",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.91,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-l", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.91},
				{ID: "ev-df-l", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.91},
			},
		},
		{
			ID:             "cand-high",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.98,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-h", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.98},
				{ID: "ev-df-h", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.98},
			},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate(ranked) error = %v", err)
	}
	winner := ranked.Results[0]
	loser := ranked.Results[1]
	if winner.Candidate.ID != "cand-high" || winner.Candidate.State != model.CandidateStateAdmitted {
		t.Fatalf("ranked winner = (%q, %q), want (cand-high, admitted)", winner.Candidate.ID, winner.Candidate.State)
	}
	if len(winner.CompetingWith) != 0 {
		t.Fatalf("ranked winner CompetingWith = %v, want empty", winner.CompetingWith)
	}
	var sawWinnerDecision, sawWinnerEdge bool
	for _, in := range winner.Intents {
		switch in.Kind {
		case evaluator.IntentAdmissionDecision:
			sawWinnerDecision = true
			if in.State != model.CandidateStateAdmitted || in.Label != string(model.CandidateStateAdmitted) {
				t.Fatalf("ranked winner decision intent = (state=%q label=%q), want admitted", in.State, in.Label)
			}
			if gotReason := in.Properties["reason"]; gotReason != evaluator.ReasonAdmitted {
				t.Fatalf("ranked winner decision reason = %q, want %q", gotReason, evaluator.ReasonAdmitted)
			}
		case evaluator.IntentEdge:
			sawWinnerEdge = true
			if in.State != model.CandidateStateAdmitted || in.Label != "CORRELATES_DEPLOYABLE_UNIT" {
				t.Fatalf("ranked winner derive edge intent = %+v, want admitted CORRELATES_DEPLOYABLE_UNIT", in)
			}
		}
	}
	if !sawWinnerDecision || !sawWinnerEdge {
		t.Fatalf("ranked winner Intents = %+v, want both admitted admission_decision and derive edge intent", winner.Intents)
	}

	if loser.Candidate.ID != "cand-low" || loser.Candidate.State != model.CandidateStateSuperseded {
		t.Fatalf("ranked loser = (%q, %q), want (cand-low, superseded)", loser.Candidate.ID, loser.Candidate.State)
	}
	var sawLoserDecision bool
	for _, in := range loser.Intents {
		if in.Kind == evaluator.IntentAdmissionDecision {
			sawLoserDecision = true
			if in.State != model.CandidateStateSuperseded || in.Label != string(model.CandidateStateSuperseded) {
				t.Fatalf("ranked loser decision intent = (state=%q label=%q), want superseded", in.State, in.Label)
			}
			if gotReason := in.Properties["reason"]; gotReason != evaluator.ReasonOutranked {
				t.Fatalf("ranked loser decision reason = %q, want %q", gotReason, evaluator.ReasonOutranked)
			}
			continue
		}
		t.Fatalf("ranked loser emitted unexpected derive intent %+v", in)
	}
	if !sawLoserDecision {
		t.Fatalf("ranked loser missing superseded admission_decision intent")
	}

	// Partial tie: two equal top-confidence candidates abstain as ambiguous with
	// zero derive writes while a strictly lower-confidence peer is superseded.
	partialTie, err := Evaluate(p, []model.Candidate{
		{
			ID:             "cand-top-a",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.97,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-ta", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.97},
				{ID: "ev-df-ta", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.97},
			},
		},
		{
			ID:             "cand-top-b",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.97,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-tb", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.97},
				{ID: "ev-df-tb", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.97},
			},
		},
		{
			ID:             "cand-lower",
			Kind:           "deployable_unit",
			CorrelationKey: "repo-1:api",
			Confidence:     0.91,
			State:          model.CandidateStateProvisional,
			Evidence: []model.EvidenceAtom{
				{ID: "ev-repo-lo", SourceSystem: "git", EvidenceType: "repository_identity", ScopeID: "scope-1", Key: "repo_id", Value: "repo-1", Confidence: 0.91},
				{ID: "ev-df-lo", SourceSystem: "git", EvidenceType: "dockerfile", ScopeID: "scope-1", Key: "image", Value: "api", Confidence: 0.91},
			},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate(partialTie) error = %v", err)
	}
	for _, r := range partialTie.Results {
		for _, in := range r.Intents {
			if in.Kind != evaluator.IntentAdmissionDecision {
				t.Fatalf("partialTie candidate %q emitted unexpected derive intent %+v", r.Candidate.ID, in)
			}
			if in.State != r.Candidate.State {
				t.Fatalf("partialTie candidate %q intent state %q != candidate state %q", r.Candidate.ID, in.State, r.Candidate.State)
			}
		}
		if r.Candidate.ID == "cand-lower" {
			if r.Candidate.State != model.CandidateStateSuperseded {
				t.Fatalf("partialTie lower candidate state = %q, want superseded", r.Candidate.State)
			}
		} else {
			if r.Candidate.State != model.CandidateStateAmbiguous {
				t.Fatalf("partialTie top candidate %q state = %q, want ambiguous", r.Candidate.ID, r.Candidate.State)
			}
			if len(r.CompetingWith) != 1 {
				t.Fatalf("partialTie top candidate %q CompetingWith = %v, want 1 top peer", r.Candidate.ID, r.CompetingWith)
			}
		}
	}
}
