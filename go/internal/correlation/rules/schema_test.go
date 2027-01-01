// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"fmt"
	"math"
	"strings"
	"testing"

	corrpack "github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func TestRulePackValidateAcceptsKnownRuleKinds(t *testing.T) {
	t.Parallel()

	pack := RulePack{
		Name:                   "container_core",
		MinAdmissionConfidence: 0.75,
		RequiredEvidence: []EvidenceRequirement{
			{
				Name:     "runtime-image",
				MinCount: 1,
				MatchAll: []EvidenceSelector{
					{Field: EvidenceFieldEvidenceType, Value: "dockerfile"},
					{Field: EvidenceFieldKey, Value: "image"},
				},
			},
		},
		Rules: []Rule{
			{Name: "extract_service_name", Kind: RuleKindExtractKey},
			{Name: "match_release_to_image", Kind: RuleKindMatch, MaxMatches: 4},
			{Name: "admit_container_workload", Kind: RuleKindAdmit},
			{Name: "derive_workload_name", Kind: RuleKindDerive},
			{Name: "explain_join", Kind: RuleKindExplain},
		},
	}

	if err := pack.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
}

func TestRulePackValidateRejectsUnknownRuleKind(t *testing.T) {
	t.Parallel()

	pack := RulePack{
		Name: "broken",
		Rules: []Rule{
			{Name: "unknown", Kind: RuleKind("mystery")},
		},
	}

	if err := pack.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want non-nil")
	}
}

func TestRulePackValidateRejectsOutOfRangeAdmissionThreshold(t *testing.T) {
	t.Parallel()

	pack := RulePack{
		Name:                   "too_confident",
		MinAdmissionConfidence: 1.1,
		Rules: []Rule{
			{Name: "admit_container_workload", Kind: RuleKindAdmit},
		},
	}

	if err := pack.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want non-nil")
	}
}

func TestRulePackValidateRejectsInvalidEvidenceRequirement(t *testing.T) {
	t.Parallel()

	pack := RulePack{
		Name:                   "broken-structure",
		MinAdmissionConfidence: 0.8,
		RequiredEvidence: []EvidenceRequirement{
			{
				Name:     "invalid",
				MinCount: 1,
				MatchAll: []EvidenceSelector{
					{Field: EvidenceField("mystery"), Value: "value"},
				},
			},
		},
		Rules: []Rule{
			{Name: "admit_container_workload", Kind: RuleKindAdmit},
		},
	}

	if err := pack.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want non-nil")
	}
}

func validPackForBounds() RulePack {
	return RulePack{
		Name:                   "bounds",
		MinAdmissionConfidence: 0.8,
		Rules: []Rule{
			{Name: "extract", Kind: RuleKindExtractKey},
			{Name: "match", Kind: RuleKindMatch, MaxMatches: 2},
		},
	}
}

func TestRulePackValidateEnforcesHardBounds(t *testing.T) {
	t.Parallel()

	tooManyRules := validPackForBounds()
	tooManyRules.Rules = nil
	for i := 0; i <= MaxRulesPerPack; i++ {
		tooManyRules.Rules = append(tooManyRules.Rules, Rule{Name: fmt.Sprintf("r%d", i), Kind: RuleKindExtractKey})
	}

	tests := []struct {
		name    string
		mutate  func(*RulePack)
		pack    *RulePack
		wantErr string
	}{
		{name: "valid", mutate: func(*RulePack) {}},
		{name: "match without max matches", mutate: func(p *RulePack) { p.Rules[1].MaxMatches = 0 }, wantErr: "max matches"},
		{name: "match negative max matches", mutate: func(p *RulePack) { p.Rules[1].MaxMatches = -1 }, wantErr: "max matches"},
		{name: "match above ceiling", mutate: func(p *RulePack) { p.Rules[1].MaxMatches = MaxRuleMatches + 1 }, wantErr: "max matches"},
		{name: "match at ceiling", mutate: func(p *RulePack) { p.Rules[1].MaxMatches = MaxRuleMatches }},
		{name: "non match rule may leave max matches zero", mutate: func(p *RulePack) { p.Rules[0].MaxMatches = 0 }},
		{name: "nan threshold", mutate: func(p *RulePack) { p.MinAdmissionConfidence = math.NaN() }, wantErr: "min admission confidence"},
		{name: "inf threshold", mutate: func(p *RulePack) { p.MinAdmissionConfidence = math.Inf(1) }, wantErr: "min admission confidence"},
		{name: "duplicate rule name", mutate: func(p *RulePack) { p.Rules[1].Name = "extract" }, wantErr: "duplicate rule name"},
		{name: "duplicate requirement name", mutate: func(p *RulePack) {
			req := EvidenceRequirement{Name: "r", MinCount: 1, MatchAll: []EvidenceSelector{{Field: EvidenceFieldKey, Value: "k"}}}
			p.RequiredEvidence = []EvidenceRequirement{req, req}
		}, wantErr: "duplicate evidence requirement"},
		{name: "too many rules", pack: &tooManyRules, wantErr: "at most"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pack := validPackForBounds()
			if tc.pack != nil {
				pack = *tc.pack
			} else {
				tc.mutate(&pack)
			}
			err := pack.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestExtractEvidenceSelectorsPreservesEqualsAlongsideListEmpty(t *testing.T) {
	t.Parallel()
	ecs := "ecs"
	got := extractEvidenceSelectors(corrpack.Predicate{
		Op: corrpack.PredAllOf,
		Of: []corrpack.Predicate{
			{Op: corrpack.PredListEmpty, Over: "left.attributes.attachments"},
			{
				Op:    corrpack.PredEquals,
				Left:  &corrpack.Expr{Ref: "left.attributes.evidence_type"},
				Right: &corrpack.Expr{Literal: &ecs},
			},
		},
	})
	if len(got) != 1 || got[0].Field != EvidenceFieldEvidenceType || got[0].Value != "ecs" {
		t.Fatalf("extractEvidenceSelectors(AllOf(ListEmpty, Equals)) = %+v, want [{evidence_type ecs}]", got)
	}
}
