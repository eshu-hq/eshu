// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

func TestEvaluateAdmitsAndStampsIntents(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	digest, err := p.Digest()
	if err != nil {
		t.Fatal(err)
	}
	res := mustEvaluate(t, p, []evaluator.Fact{instance("acct", "inst-1", nil), profile("acct", "prof-1")})

	if got := states(res)["inst-1->prof-1"]; got != model.CandidateStateAdmitted {
		t.Fatalf("state = %q, want admitted (decisions: %+v)", got, res.Decisions)
	}
	edges := intentsOfKind(res, evaluator.IntentEdge)
	if len(edges) != 1 {
		t.Fatalf("edge intents = %d, want 1", len(edges))
	}
	edge := edges[0]
	if edge.Label != "USES_INSTANCE_PROFILE" || edge.From != instanceARN || edge.To != profileARN {
		t.Errorf("edge = %+v, want USES_INSTANCE_PROFILE %s -> %s", edge, instanceARN, profileARN)
	}
	if edge.PackName != "ec2_uses_profile" || edge.PackVersion != "1.0.0" || edge.PackDigest != digest {
		t.Errorf("edge pack stamp = %s %s %s, want ec2_uses_profile 1.0.0 %s", edge.PackName, edge.PackVersion, edge.PackDigest, digest)
	}
	wantRules := []string{
		"extract-instance-profile-arn", "extract-profile-arn", "match-instance-to-profile",
		"admit-ec2-uses-profile", "derive-ec2-uses-profile", "explain-ec2-uses-profile",
	}
	if !slices.Equal(edge.MatchedRules, wantRules) {
		t.Errorf("matched rules = %v, want %v", edge.MatchedRules, wantRules)
	}
	if edge.TruthLevel != pack.TruthLevelDerived || edge.RetractionKey == "" {
		t.Errorf("truth level %q retraction key %q, want derived and non-empty", edge.TruthLevel, edge.RetractionKey)
	}
	if edge.Properties["source_fact"] != "inst-1" {
		t.Errorf("edge properties = %v, want source_fact inst-1", edge.Properties)
	}
	decisions := intentsOfKind(res, evaluator.IntentAdmissionDecision)
	if len(decisions) != 1 || decisions[0].State != model.CandidateStateAdmitted || decisions[0].RetractionKey != edge.RetractionKey {
		t.Fatalf("admission_decision intents = %+v, want one admitted sharing the edge retraction key", decisions)
	}
	if res.PackDigest != digest || res.Stats.ByState[model.CandidateStateAdmitted] != 1 || res.Stats.Intents != len(res.Intents) {
		t.Errorf("result digest/stats = %s %+v", res.PackDigest, res.Stats)
	}
	if d := res.Decisions[0]; d.Explanation["message"] == "" || d.Explanation["profile_arn"] != profileARN {
		t.Errorf("explanation = %v, want message and resolved profile_arn", d.Explanation)
	}
}

func TestEvaluateSuppressesWithoutEvidence(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	tests := []struct {
		name       string
		facts      []evaluator.Fact
		wantState  model.CandidateState
		wantReason string
	}{
		{"profile fact absent", []evaluator.Fact{instance("acct", "inst-1", nil)}, model.CandidateStateMissingEvidence, evaluator.ReasonNoMatch},
		{"profile in another scope under same_scope", []evaluator.Fact{instance("acct-a", "inst-1", nil), profile("acct-b", "prof-1")}, model.CandidateStateMissingEvidence, evaluator.ReasonNoMatch},
		{
			"instance has no profile attribute",
			[]evaluator.Fact{
				fact("aws_ec2_instance", "acct", "inst-1", map[string]any{"arn": instanceARN}), profile("acct", "prof-1"),
			},
			model.CandidateStateMissingEvidence, evaluator.ReasonKeyUnresolved,
		},
		{
			"profile arn differs in case only",
			[]evaluator.Fact{
				instance("acct", "inst-1", nil),
				fact("aws_iam_instance_profile", "acct", "prof-1", map[string]any{"arn": "ARN:AWS:IAM::111122223333:INSTANCE-PROFILE/WEB"}),
			},
			model.CandidateStateMissingEvidence, evaluator.ReasonNoMatch,
		},
		{
			"stale profile",
			[]evaluator.Fact{
				instance("acct", "inst-1", nil),
				{ID: "prof-1", Kind: "aws_iam_instance_profile", ScopeID: "acct", Stale: true, Attributes: map[string]any{"arn": profileARN}},
			},
			model.CandidateStateStale, evaluator.ReasonStaleEvidence,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := mustEvaluate(t, p, tc.facts)
			d := decisionByLeft(t, res, "inst-1")
			if d.State != tc.wantState || d.Reason != tc.wantReason {
				t.Fatalf("decision = %s/%s, want %s/%s", d.State, d.Reason, tc.wantState, tc.wantReason)
			}
			if n := len(intentsOfKind(res, evaluator.IntentEdge)); n != 0 {
				t.Fatalf("edge intents = %d, want 0 for a non-admitted decision", n)
			}
			if n := len(intentsOfKind(res, evaluator.IntentAdmissionDecision)); n != 1 {
				t.Fatalf("admission_decision intents = %d, want 1 so the negative outcome stays visible", n)
			}
		})
	}
}

func TestEvaluateCrossScopeIndexJoinsAcrossScopes(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "iam_instance_profile_role")
	role := fact("aws_iam_role", "global", "role-1", map[string]any{"arn": "arn:aws:iam::111122223333:role/web"})
	prof := fact("aws_iam_instance_profile", "us-east-1", "prof-1", map[string]any{
		"arn": profileARN, "roles": []any{map[string]any{"arn": "arn:aws:iam::111122223333:role/web"}},
	})
	res := mustEvaluate(t, p, []evaluator.Fact{prof, role})
	if got := states(res)["prof-1->role-1"]; got != model.CandidateStateAdmitted {
		t.Fatalf("cross_scope join state = %q, want admitted", got)
	}
	// Same data under same_scope semantics must not join: flip the input scope.
	same := p
	same.Inputs = slices.Clone(p.Inputs)
	for i := range same.Inputs {
		same.Inputs[i].Scope = pack.ScopeSame
	}
	res = mustEvaluate(t, same, []evaluator.Fact{prof, role})
	if got := decisionByLeft(t, res, "prof-1").State; got != model.CandidateStateMissingEvidence {
		t.Fatalf("same_scope join state = %q, want missing_evidence", got)
	}
}

func TestEvaluateIndexConflictPolicies(t *testing.T) {
	t.Parallel()

	dup := func(id string) evaluator.Fact { return profile("acct", id) }
	t.Run("mark_ambiguous abstains and names the claimants", func(t *testing.T) {
		t.Parallel()
		res := mustEvaluate(t, loadPilot(t, "ec2_uses_profile"), []evaluator.Fact{instance("acct", "inst-1", nil), dup("prof-b"), dup("prof-a")})
		d := decisionByLeft(t, res, "inst-1")
		if d.State != model.CandidateStateAmbiguous || d.Reason != evaluator.ReasonIndexAmbiguous {
			t.Fatalf("decision = %s/%s, want ambiguous/index_ambiguous", d.State, d.Reason)
		}
		if !slices.Equal(d.CompetingWith, []string{"prof-a", "prof-b"}) {
			t.Errorf("CompetingWith = %v, want both claimants in sorted order", d.CompetingWith)
		}
		if n := len(intentsOfKind(res, evaluator.IntentEdge)); n != 0 {
			t.Errorf("edge intents = %d, want 0 for an ambiguous join", n)
		}
	})
	t.Run("more claimants than max_matches is a conflict", func(t *testing.T) {
		t.Parallel()
		p := loadPilot(t, "ec2_uses_profile")
		for i := range p.Rules {
			if p.Rules[i].Kind == pack.RuleKindMatch {
				p.Rules[i].MaxMatches = ptr(2)
			}
		}
		res := mustEvaluate(t, p, []evaluator.Fact{instance("acct", "inst-1", nil), dup("p1"), dup("p2"), dup("p3")})
		d := decisionByLeft(t, res, "inst-1")
		if d.State != model.CandidateStateConflict || d.Reason != evaluator.ReasonMaxMatches || len(d.CompetingWith) != 2 {
			t.Fatalf("decision = %s/%s competing=%v, want conflict/max_matches_exceeded listing 2", d.State, d.Reason, d.CompetingWith)
		}
	})
	t.Run("first_writer_wins keeps the first in sorted order, not input order", func(t *testing.T) {
		t.Parallel()
		p := loadPilot(t, "s3_logs_to")
		src := fact("aws_s3_bucket", "acct", "src", map[string]any{"arn": "arn:aws:s3:::src", "name": "src", "logging_target_bucket": " Logs "})
		mk := func(id string) evaluator.Fact {
			return fact("aws_s3_bucket", "acct", id, map[string]any{"arn": "arn:aws:s3:::" + id, "name": "logs"})
		}
		for _, order := range [][]evaluator.Fact{{src, mk("z-logs"), mk("a-logs")}, {mk("a-logs"), mk("z-logs"), src}} {
			res := mustEvaluate(t, p, order)
			d := decisionByLeft(t, res, "src")
			if d.State != model.CandidateStateAdmitted || d.RightFactID != "a-logs" {
				t.Fatalf("decision = %s right=%q, want admitted to a-logs", d.State, d.RightFactID)
			}
			if res.Stats.Shadowed != 1 {
				t.Errorf("Shadowed = %d, want 1", res.Stats.Shadowed)
			}
		}
	})
}

func TestEvaluateConfidenceStates(t *testing.T) {
	t.Parallel()

	facts := []evaluator.Fact{instance("acct", "inst-1", nil), profile("acct", "prof-1")}
	prov := 0.8
	tests := []struct {
		name      string
		conf, min float64
		prov      *float64
		want      model.CandidateState
		reason    string
	}{
		{"at threshold admits", 0.9, 0.9, nil, model.CandidateStateAdmitted, evaluator.ReasonAdmitted},
		{"just below threshold rejects", 0.89, 0.9, nil, model.CandidateStateRejected, evaluator.ReasonLowConfidence},
		{"provisional band", 0.85, 0.9, &prov, model.CandidateStateProvisional, evaluator.ReasonBelowThreshold},
		{"below provisional band rejects", 0.7, 0.9, &prov, model.CandidateStateRejected, evaluator.ReasonLowConfidence},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := loadPilot(t, "ec2_uses_profile")
			for i := range p.Rules {
				if p.Rules[i].Kind == pack.RuleKindAdmit {
					p.Rules[i].Confidence, p.Rules[i].MinConfidence, p.Rules[i].ProvisionalMinConfidence = ptr(tc.conf), ptr(tc.min), tc.prov
				}
			}
			res := mustEvaluate(t, p, facts)
			d := decisionByLeft(t, res, "inst-1")
			if d.State != tc.want || d.Reason != tc.reason {
				t.Fatalf("decision = %s/%s, want %s/%s", d.State, d.Reason, tc.want, tc.reason)
			}
			if tc.want != model.CandidateStateAdmitted && len(intentsOfKind(res, evaluator.IntentEdge)) != 0 {
				t.Fatal("a non-admitted decision emitted a graph intent")
			}
		})
	}
}

// tiePack gives profile "prof-1" two roles that both resolve, so one left fact
// yields two admitted candidates, then groups them as competitors.
func tiePack(t *testing.T, policy pack.TiePolicy, secondRuleConfidence float64) pack.Pack {
	t.Helper()
	p := loadPilot(t, "iam_instance_profile_role")
	p.TiePolicy = policy
	group := &pack.Expr{Ref: "left.id"}
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindAdmit {
			p.Rules[i].GroupBy = group
			second := p.Rules[i]
			second.Name = "admit-profile-role-fallback"
			second.Confidence = ptr(secondRuleConfidence)
			second.MinConfidence = ptr(0.5)
			p.Rules = append(p.Rules, second)
			break
		}
	}
	return p
}

func twoRoleFacts() []evaluator.Fact {
	roles := []any{map[string]any{"arn": "arn:aws:iam::1:role/a"}, map[string]any{"arn": "arn:aws:iam::1:role/b"}}
	return []evaluator.Fact{
		fact("aws_iam_instance_profile", "g", "prof-1", map[string]any{"arn": profileARN, "roles": roles}),
		fact("aws_iam_role", "g", "role-a", map[string]any{"arn": "arn:aws:iam::1:role/a"}),
		fact("aws_iam_role", "g", "role-b", map[string]any{"arn": "arn:aws:iam::1:role/b"}),
	}
}

func TestEvaluateTiePolicies(t *testing.T) {
	t.Parallel()

	count := func(res evaluator.Result, s model.CandidateState) int { return res.Stats.ByState[s] }
	t.Run("one-to-many without group_by is not a competition", func(t *testing.T) {
		t.Parallel()
		res := mustEvaluate(t, loadPilot(t, "iam_instance_profile_role"), twoRoleFacts())
		if count(res, model.CandidateStateAdmitted) != 2 || len(intentsOfKind(res, evaluator.IntentEdge)) != 2 {
			t.Fatalf("stats = %+v, want both role edges admitted", res.Stats.ByState)
		}
	})
	t.Run("equal confidence abstains instead of picking by id", func(t *testing.T) {
		t.Parallel()
		res := mustEvaluate(t, tiePack(t, pack.TieAbstainAmbiguous, 0.9), twoRoleFacts())
		// The two primary-rule candidates tie at 0.95; the fallback rule (0.9) is outranked.
		if count(res, model.CandidateStateAmbiguous) != 2 || count(res, model.CandidateStateSuperseded) != 2 || count(res, model.CandidateStateAdmitted) != 0 {
			t.Fatalf("ByState = %+v, want 2 ambiguous + 2 superseded + 0 admitted", res.Stats.ByState)
		}
		if n := len(intentsOfKind(res, evaluator.IntentEdge)); n != 0 {
			t.Fatalf("edges = %d, want none: an ambiguous group publishes nothing", n)
		}
		for _, d := range res.Decisions {
			if d.State == model.CandidateStateAmbiguous && (d.Reason != evaluator.ReasonTiedConfidence || len(d.CompetingWith) != 1) {
				t.Errorf("ambiguous decision = %+v, want tied_confidence naming the other tied candidate", d)
			}
		}
	})
	t.Run("a strictly higher confidence wins and the rest are superseded", func(t *testing.T) {
		t.Parallel()
		facts := twoRoleFacts()
		facts[0].Attributes["roles"] = []any{map[string]any{"arn": "arn:aws:iam::1:role/a"}}
		res := mustEvaluate(t, tiePack(t, pack.TieAbstainAmbiguous, 0.9), facts)
		if count(res, model.CandidateStateAdmitted) != 1 || count(res, model.CandidateStateSuperseded) != 1 {
			t.Fatalf("ByState = %+v, want 1 admitted + 1 superseded", res.Stats.ByState)
		}
		for _, d := range res.Decisions {
			if d.State == model.CandidateStateAdmitted && d.Rule != "admit-profile-role" {
				t.Errorf("winner rule = %q, want the 0.95 rule", d.Rule)
			}
		}
	})
	t.Run("abstain_on_conflict marks every competitor conflict", func(t *testing.T) {
		t.Parallel()
		facts := twoRoleFacts()
		facts[0].Attributes["roles"] = []any{map[string]any{"arn": "arn:aws:iam::1:role/a"}}
		res := mustEvaluate(t, tiePack(t, pack.TieAbstainOnConflict, 0.9), facts)
		if count(res, model.CandidateStateConflict) != 2 || count(res, model.CandidateStateAdmitted) != 0 {
			t.Fatalf("ByState = %+v, want 2 conflict + 0 admitted", res.Stats.ByState)
		}
	})
}

func TestEvaluateForEachBounds(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "iam_instance_profile_role") // for_each max is 4
	roles := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{"arn": fmt.Sprintf("arn:aws:iam::1:role/r%d", i)}
		}
		return out
	}
	build := func(n int) []evaluator.Fact {
		facts := []evaluator.Fact{fact("aws_iam_instance_profile", "g", "prof-1", map[string]any{"arn": profileARN, "roles": roles(n)})}
		for i := 0; i < n; i++ {
			facts = append(facts, fact("aws_iam_role", "g", fmt.Sprintf("role-%d", i), map[string]any{"arn": fmt.Sprintf("arn:aws:iam::1:role/r%d", i)}))
		}
		return facts
	}
	if res := mustEvaluate(t, p, build(4)); res.Stats.ByState[model.CandidateStateAdmitted] != 4 {
		t.Fatalf("at the bound: ByState = %+v, want 4 admitted", res.Stats.ByState)
	}
	over := mustEvaluate(t, p, build(5))
	if over.Stats.ByState[model.CandidateStateAdmitted] != 0 || over.Stats.ByReason[evaluator.ReasonForEachOverflow] != 1 {
		t.Fatalf("over the bound: ByState=%+v ByReason=%+v, want no admission and one for_each_overflow", over.Stats.ByState, over.Stats.ByReason)
	}
	if n := len(intentsOfKind(over, evaluator.IntentEdge)); n != 0 {
		t.Fatalf("over the bound emitted %d edges; overflow must abstain, never truncate", n)
	}
	if d := decisionByLeft(t, over, "prof-1"); d.State != model.CandidateStateConflict || d.Reason != evaluator.ReasonForEachOverflow {
		t.Fatalf("over the bound decision = %s/%s, want conflict/for_each_overflow (over-bound evidence, not absent evidence)", d.State, d.Reason)
	}
	notList := []evaluator.Fact{fact("aws_iam_instance_profile", "g", "prof-1", map[string]any{"arn": profileARN, "roles": "oops"})}
	if d := decisionByLeft(t, mustEvaluate(t, p, notList), "prof-1"); d.State != model.CandidateStateMissingEvidence {
		t.Fatalf("non-list for_each target state = %q, want missing_evidence", d.State)
	}
}

func TestEvaluateDuplicateElementKeysKeepDistinctDecisions(t *testing.T) {
	t.Parallel()

	roles := []any{map[string]any{"arn": "arn:aws:iam::1:role/a"}, map[string]any{"arn": "arn:aws:iam::1:role/a"}}
	res := mustEvaluate(t, loadPilot(t, "iam_instance_profile_role"), []evaluator.Fact{
		fact("aws_iam_instance_profile", "g", "prof-1", map[string]any{"arn": profileARN, "roles": roles}),
		fact("aws_iam_role", "g", "role-a", map[string]any{"arn": "arn:aws:iam::1:role/a"}),
	})
	if len(res.Decisions) != 2 || res.Decisions[0].ID == res.Decisions[1].ID {
		t.Fatalf("decisions = %+v, want two distinct decision IDs", res.Decisions)
	}
	// Both write the same edge with identical content, which dedupes rather than collides.
	if n := len(intentsOfKind(res, evaluator.IntentEdge)); n != 1 {
		t.Fatalf("edges = %d, want 1 deduplicated edge", n)
	}
}

func TestEvaluateTruthCeilingClamps(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	tests := []struct {
		name        string
		instTier    pack.TruthLevel
		wantLevel   pack.TruthLevel
		wantClamped bool
	}{
		{"unset evidence tier counts as the core ceiling", "", pack.TruthLevelDerived, false},
		{"derived evidence keeps derived", pack.TruthLevelDerived, pack.TruthLevelDerived, false},
		{"exact evidence is still capped at derived", pack.TruthLevelExact, pack.TruthLevelDerived, false},
		{"partial evidence clamps the output down", pack.TruthLevelPartial, pack.TruthLevelPartial, true},
		{"fallback evidence clamps further", pack.TruthLevelFallback, pack.TruthLevelFallback, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inst := instance("acct", "inst-1", nil)
			inst.TruthLevel = tc.instTier
			res := mustEvaluate(t, p, []evaluator.Fact{inst, profile("acct", "prof-1")})
			edges := intentsOfKind(res, evaluator.IntentEdge)
			if len(edges) != 1 || edges[0].TruthLevel != tc.wantLevel {
				t.Fatalf("edges = %+v, want one at %q", edges, tc.wantLevel)
			}
			d := decisionByLeft(t, res, "inst-1")
			if d.TruthClamped != tc.wantClamped || d.TruthLevel != tc.wantLevel {
				t.Errorf("decision truth = %q clamped=%v, want %q clamped=%v", d.TruthLevel, d.TruthClamped, tc.wantLevel, tc.wantClamped)
			}
			if got := res.Stats.Clamped; (got == 1) != tc.wantClamped {
				t.Errorf("Stats.Clamped = %d, want clamped=%v", got, tc.wantClamped)
			}
		})
	}
	t.Run("a pack cannot declare a level above the ceiling", func(t *testing.T) {
		t.Parallel()
		bad := loadPilot(t, "ec2_uses_profile")
		bad.TruthCeiling = pack.TruthLevelExact
		if _, err := evaluator.Evaluate(bad, nil); !errors.Is(err, pack.ErrInvalid) {
			t.Fatalf("Evaluate(truth_ceiling exact) error = %v, want ErrInvalid", err)
		}
		bad = loadPilot(t, "ec2_uses_profile")
		bad.TruthCeiling = pack.TruthLevelPartial // output still declares derived
		if _, err := evaluator.Evaluate(bad, nil); !errors.Is(err, pack.ErrInvalid) {
			t.Fatalf("Evaluate(output above ceiling) error = %v, want ErrInvalid", err)
		}
	})
}

func TestEvaluateFailsClosedOnBoundsAndBadInput(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	t.Run("invalid pack", func(t *testing.T) {
		t.Parallel()
		bad := p
		bad.Rules = slices.Clone(p.Rules)
		bad.Rules[3].Confidence = ptr(math.NaN())
		if _, err := evaluator.Evaluate(bad, nil); !errors.Is(err, pack.ErrInvalid) {
			t.Fatalf("error = %v, want ErrInvalid", err)
		}
	})
	t.Run("too many input facts", func(t *testing.T) {
		t.Parallel()
		small := p
		small.Limits.MaxInputFacts = 2
		facts := []evaluator.Fact{instance("a", "i1", nil), instance("a", "i2", nil), profile("a", "p1")}
		if _, err := evaluator.Evaluate(small, facts); !errors.Is(err, evaluator.ErrInputLimit) {
			t.Fatalf("error = %v, want ErrInputLimit", err)
		}
	})
	t.Run("intent limit returns an error and no partial result", func(t *testing.T) {
		t.Parallel()
		small := p
		small.Limits.MaxIntents = 1 // one edge + one admission_decision needs 2
		res, err := evaluator.Evaluate(small, []evaluator.Fact{instance("a", "i1", nil), profile("a", "p1")})
		if !errors.Is(err, evaluator.ErrIntentLimit) {
			t.Fatalf("error = %v, want ErrIntentLimit", err)
		}
		if len(res.Intents) != 0 || len(res.Decisions) != 0 {
			t.Fatalf("result = %+v, want empty on error", res)
		}
	})
	t.Run("malformed and duplicate facts", func(t *testing.T) {
		t.Parallel()
		for name, facts := range map[string][]evaluator.Fact{
			"blank id":      {fact("aws_ec2_instance", "a", "", nil)},
			"blank scope":   {fact("aws_ec2_instance", "", "i1", nil)},
			"duplicate":     {instance("a", "i1", nil), instance("a", "i1", nil)},
			"unknown level": {{ID: "i1", Kind: "k", ScopeID: "a", TruthLevel: "certain"}},
		} {
			if _, err := evaluator.Evaluate(p, facts); !errors.Is(err, evaluator.ErrInvalidFact) {
				t.Errorf("%s: error = %v, want ErrInvalidFact", name, err)
			}
		}
		// The same ID in different scopes is legitimate.
		if _, err := evaluator.Evaluate(p, []evaluator.Fact{instance("a", "i1", nil), instance("b", "i1", nil)}); err != nil {
			t.Errorf("same id in two scopes: error = %v, want nil", err)
		}
	})
	t.Run("same intent identity with different content collides", func(t *testing.T) {
		t.Parallel()
		// Two instance facts share an ARN (same edge identity) but differ in source_fact.
		_, err := evaluator.Evaluate(p, []evaluator.Fact{instance("a", "i1", nil), instance("a", "i2", nil), profile("a", "p1")})
		if !errors.Is(err, evaluator.ErrIntentCollision) {
			t.Fatalf("error = %v, want ErrIntentCollision", err)
		}
	})
	t.Run("an output that cannot resolve downgrades the decision and emits nothing", func(t *testing.T) {
		t.Parallel()
		noARN := fact("aws_ec2_instance", "a", "i1", map[string]any{"iam_instance_profile_arn": profileARN}) // no attributes.arn for the edge source
		res := mustEvaluate(t, p, []evaluator.Fact{noARN, profile("a", "p1")})
		d := decisionByLeft(t, res, "i1")
		if d.State != model.CandidateStateMissingEvidence || d.Reason != evaluator.ReasonOutputUnresolved {
			t.Fatalf("decision = %s/%s, want missing_evidence/output_unresolved", d.State, d.Reason)
		}
		if n := len(intentsOfKind(res, evaluator.IntentEdge)); n != 0 {
			t.Fatalf("edges = %d, want 0: never publish a partial write set", n)
		}
	})
}

// TestEvaluateIsOrderIndependent proves the result is a pure function of the
// fact set across a scenario that exercises every state the evaluator can emit.
func TestEvaluateIsOrderIndependent(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	facts := []evaluator.Fact{
		instance("acct", "i-ok", nil),
		fact("aws_ec2_instance", "acct", "i-ambiguous", map[string]any{"arn": "arn:aws:ec2:::instance/a", "iam_instance_profile_arn": "arn:aws:iam::1:instance-profile/dup"}),
		fact("aws_ec2_instance", "acct", "i-missing", map[string]any{"arn": "arn:aws:ec2:::instance/m", "iam_instance_profile_arn": "arn:aws:iam::1:instance-profile/none"}),
		profile("acct", "p-1"),
		fact("aws_iam_instance_profile", "acct", "p-dup-1", map[string]any{"arn": "arn:aws:iam::1:instance-profile/dup"}),
		fact("aws_iam_instance_profile", "acct", "p-dup-2", map[string]any{"arn": "arn:aws:iam::1:instance-profile/dup"}),
	}
	want := mustEvaluate(t, p, facts)
	if want.Stats.ByState[model.CandidateStateAdmitted] != 1 || want.Stats.ByState[model.CandidateStateAmbiguous] != 1 || want.Stats.ByState[model.CandidateStateMissingEvidence] != 1 {
		t.Fatalf("scenario states = %+v, want one each of admitted, ambiguous, missing_evidence", want.Stats.ByState)
	}
	rng := rand.New(rand.NewSource(13743))
	for i := 0; i < 50; i++ {
		shuffled := slices.Clone(facts)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		if got := mustEvaluate(t, p, shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("permutation %d changed the result:\n got %+v\nwant %+v", i, got, want)
		}
	}
	// Evaluate must not reorder the caller's slice.
	original := slices.Clone(facts)
	mustEvaluate(t, p, facts)
	if !reflect.DeepEqual(facts, original) {
		t.Fatal("Evaluate mutated the caller's fact slice")
	}
}

// TestEvaluateRendersNodeAndNodePropertiesIntents covers the two output kinds
// the AWS pilot packs do not use.
func TestEvaluateRendersNodeAndNodePropertiesIntents(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	p.Outputs = append(p.Outputs,
		pack.Output{
			Name: "profile-node", Kind: pack.OutputNode, Label: "InstanceProfile",
			ID:         &pack.Expr{Ref: "right.attributes.arn"},
			Properties: map[string]pack.Expr{"name": {Ref: "right.attributes.arn", Normalize: []pack.Normalizer{{Op: pack.NormARNTail}}}},
			TruthLevel: pack.TruthLevelDerived,
		},
		pack.Output{
			Name: "instance-properties", Kind: pack.OutputNodeProperties,
			ID:         &pack.Expr{Ref: "left.attributes.arn"},
			Properties: map[string]pack.Expr{"instance_profile": {Ref: "key"}},
		},
	)
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindDerive {
			p.Rules[i].Emit = append(p.Rules[i].Emit, "profile-node", "instance-properties")
		}
	}
	digest, err := p.Digest()
	if err != nil {
		t.Fatal(err)
	}
	res := mustEvaluate(t, p, []evaluator.Fact{instance("acct", "inst-1", nil), profile("acct", "prof-1")})

	nodes := intentsOfKind(res, evaluator.IntentNode)
	if len(nodes) != 1 || nodes[0].ID != profileARN || nodes[0].Label != "InstanceProfile" || nodes[0].Properties["name"] != "web" {
		t.Fatalf("node intents = %+v, want InstanceProfile %s with name web", nodes, profileARN)
	}
	props := intentsOfKind(res, evaluator.IntentNodeProperties)
	if len(props) != 1 || props[0].ID != instanceARN || props[0].Properties["instance_profile"] != profileARN {
		t.Fatalf("node_properties intents = %+v, want %s carrying instance_profile", props, instanceARN)
	}
	for _, in := range append(nodes, props...) {
		if in.PackName != "ec2_uses_profile" || in.PackVersion != "1.0.0" || in.PackDigest != digest ||
			in.TruthLevel != pack.TruthLevelDerived || in.RetractionKey == "" || in.State != model.CandidateStateAdmitted ||
			len(in.MatchedRules) != 6 || in.DecisionID == "" {
			t.Errorf("%s intent is missing part of the pack stamp: %+v", in.Kind, in)
		}
	}
}

// TestRetractionKeySurvivesALostJoin shows why the key may not read right: once
// the profile disappears the decision is missing_evidence, and it must still
// carry the key an earlier admitted run wrote under.
func TestRetractionKeySurvivesALostJoin(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "s3_external_principal_grant")
	policy := fact("aws_s3_bucket_policy", "acct", "pol-1", map[string]any{
		"bucket_arn": "arn:aws:s3:::data", "account_id": "1",
		"statements": []any{map[string]any{"effect": "Allow", "principal_account_id": "2"}},
	})
	bucket := fact("aws_s3_bucket", "acct", "b-1", map[string]any{"arn": "arn:aws:s3:::data"})
	admitted := mustEvaluate(t, p, []evaluator.Fact{policy, bucket})
	lost := mustEvaluate(t, p, []evaluator.Fact{policy})

	findings := intentsOfKind(admitted, evaluator.IntentFinding)
	if len(findings) != 1 || findings[0].RetractionKey == "" {
		t.Fatalf("admitted findings = %+v, want one with a retraction key", findings)
	}
	d := decisionByLeft(t, lost, "pol-1")
	if d.State != model.CandidateStateMissingEvidence {
		t.Fatalf("lost-join state = %q, want missing_evidence", d.State)
	}
	if d.RetractionKey != findings[0].RetractionKey {
		t.Fatalf("lost-join retraction key = %q, want the admitted run's %q so the finding can be retracted", d.RetractionKey, findings[0].RetractionKey)
	}
}

func TestEvaluateAdmitOnlyPackWithUnresolvedRetractionKeyDowngrades(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	p.Rules = slices.DeleteFunc(p.Rules, func(r pack.Rule) bool {
		return r.Kind == pack.RuleKindDerive || r.Kind == pack.RuleKindExplain
	})
	p.Outputs = nil
	p.Retraction.Key = &pack.Expr{Ref: "left.attributes.retraction_seed"}
	facts := []evaluator.Fact{instance("acct", "inst-1", nil), profile("acct", "prof-1")}

	res := mustEvaluate(t, p, facts)
	d := decisionByLeft(t, res, "inst-1")
	if d.State != model.CandidateStateMissingEvidence || d.Reason != evaluator.ReasonOutputUnresolved {
		t.Fatalf("decision = %s/%s, want missing_evidence/output_unresolved: an admitted decision must carry a retraction key", d.State, d.Reason)
	}
	for _, in := range res.Intents {
		if in.State == model.CandidateStateAdmitted {
			t.Fatalf("intent %+v is admitted although its retraction key is unresolved", in)
		}
	}

	// Positive case: the same admit-only pack with a resolvable key stays admitted.
	p.Retraction.Key = &pack.Expr{Ref: "left.id"}
	res = mustEvaluate(t, p, facts)
	if d := decisionByLeft(t, res, "inst-1"); d.State != model.CandidateStateAdmitted || d.RetractionKey != "inst-1" {
		t.Fatalf("resolvable key: decision = %s key=%q, want admitted with key inst-1", d.State, d.RetractionKey)
	}
}

// TestEvaluateUngroupedCandidateNeverJoinsAGroupByTie guards the isolation of
// candidates without group_by: a group_by value is untrusted fact data, so one
// that equals another candidate's decision ID must not pull that candidate into
// a tie group.
func TestEvaluateUngroupedCandidateNeverJoinsAGroupByTie(t *testing.T) {
	t.Parallel()

	p := loadPilot(t, "ec2_uses_profile")
	var ungrouped pack.Rule
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindAdmit {
			ungrouped = p.Rules[i]
			grouped := ungrouped
			grouped.Name = "admit-ec2-uses-profile-grouped"
			grouped.GroupBy = &pack.Expr{Ref: "left.attributes.group"}
			p.Rules = append(p.Rules, grouped)
			break
		}
	}
	profileFact := profile("acct", "prof-1")

	baseline := mustEvaluate(t, p, []evaluator.Fact{instance("acct", "inst-1", nil), profileFact})
	var victimID string
	for _, d := range baseline.Decisions {
		if d.Rule == ungrouped.Name {
			victimID = d.ID
		}
	}
	if victimID == "" {
		t.Fatalf("no decision for rule %q in %+v", ungrouped.Name, baseline.Decisions)
	}

	attack := mustEvaluate(t, p, []evaluator.Fact{instance("acct", "inst-1", map[string]any{"group": victimID}), profileFact})
	for _, d := range attack.Decisions {
		if d.State != model.CandidateStateAdmitted {
			t.Fatalf("decision %s (%s) = %s/%s, want admitted: a group_by value equal to another decision ID must not create competition", d.ID, d.Rule, d.State, d.Reason)
		}
		if d.Rule == ungrouped.Name && d.GroupKey != "" {
			t.Errorf("ungrouped decision GroupKey = %q, want empty", d.GroupKey)
		}
	}

	// Positive case: two candidates that really share a group_by value still compete.
	same := mustEvaluate(t, tiePack(t, pack.TieAbstainAmbiguous, 0.95), twoRoleFacts())
	if same.Stats.ByState[model.CandidateStateAdmitted] != 0 {
		t.Fatalf("shared group_by no longer competes: ByState = %+v", same.Stats.ByState)
	}
}

// TestEvaluateBuildIndexIsLinearUnderSharedKey pins two invariants of
// buildIndex: repeated for_each keys from one fact still collapse to a single
// bucket claimant, and 40,000 distinct facts sharing one index key scale
// linearly (8x input vs 5,000 facts stays <= 20x wall time) instead of O(k^2).
func TestEvaluateBuildIndexIsLinearUnderSharedKey(t *testing.T) {
	t.Parallel()

	t.Run("duplicate for_each elements on one right fact collapse to one claimant", func(t *testing.T) {
		t.Parallel()

		p := pack.Pack{
			APIVersion:   "correlation-pack/v1",
			Metadata:     pack.Metadata{Name: "for-each-right-dedupe", Version: "1.0.0", Domain: "test"},
			TiePolicy:    pack.TieAbstainAmbiguous,
			TruthCeiling: pack.TruthLevelDerived,
			Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: 100, MaxForEach: 8, MaxMatches: 4, MaxIntents: 100},
			Inputs: []pack.Input{
				{Name: "left", FactKind: "left_fact", Scope: pack.ScopeCross},
				{Name: "right", FactKind: "right_fact", Scope: pack.ScopeCross},
			},
			Indexes: []pack.Index{
				{Name: "by_tag", Rule: "right_key", ConflictPolicy: pack.ConflictMarkAmbiguous},
			},
			Rules: []pack.Rule{
				{Name: "left_key", Kind: pack.RuleKindExtractKey, Input: "left", Key: &pack.Expr{Ref: "fact.attributes.tag"}},
				{
					Name:    "right_key",
					Kind:    pack.RuleKindExtractKey,
					Input:   "right",
					ForEach: &pack.ForEach{Path: "fact.attributes.tags", As: "tag", Max: 4},
					Key:     &pack.Expr{Ref: "tag"},
				},
				{Name: "join", Kind: pack.RuleKindMatch, Left: "left_key", Index: "by_tag", MaxMatches: ptr(2)},
				{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
			},
			Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
		}
		res := mustEvaluate(t, p, []evaluator.Fact{
			fact("left_fact", "s1", "l1", map[string]any{"tag": "shared"}),
			fact("right_fact", "s1", "r1", map[string]any{"tags": []any{"shared", "shared", "shared"}}),
		})
		d := decisionByLeft(t, res, "l1")
		if d.State != model.CandidateStateAdmitted || d.RightFactID != "r1" {
			t.Fatalf("decision = %+v, want admitted against r1 (same fact's repeated for_each keys must dedupe)", d)
		}
	})

	t.Run("40k facts under one shared key scale linearly rather than O(k^2)", func(t *testing.T) {
		t.Parallel()

		const (
			smallCount = 5_000
			largeCount = 40_000 // 8x input: ~8x time in O(k) vs ~64x time in O(k^2)
		)
		makePack := func(n int) (pack.Pack, []evaluator.Fact) {
			p := pack.Pack{
				APIVersion:   "correlation-pack/v1",
				Metadata:     pack.Metadata{Name: "shared-key-linear", Version: "1.0.0", Domain: "test"},
				TiePolicy:    pack.TieAbstainAmbiguous,
				TruthCeiling: pack.TruthLevelDerived,
				Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: n + 10, MaxForEach: 4, MaxMatches: 4, MaxIntents: 100},
				Inputs: []pack.Input{
					{Name: "left", FactKind: "left_fact", Scope: pack.ScopeCross},
					{Name: "right", FactKind: "right_fact", Scope: pack.ScopeCross},
				},
				Indexes: []pack.Index{
					{Name: "by_shared", Rule: "right_key", ConflictPolicy: pack.ConflictMarkAmbiguous},
				},
				Rules: []pack.Rule{
					{Name: "left_key", Kind: pack.RuleKindExtractKey, Input: "left", Key: &pack.Expr{Literal: ptr("shared")}},
					{Name: "right_key", Kind: pack.RuleKindExtractKey, Input: "right", Key: &pack.Expr{Literal: ptr("shared")}},
					{Name: "join", Kind: pack.RuleKindMatch, Left: "left_key", Index: "by_shared", MaxMatches: ptr(3)},
					{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
				},
				Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
			}
			facts := make([]evaluator.Fact, 0, n+1)
			facts = append(facts, fact("left_fact", "s1", "l1", nil))
			for i := 0; i < n; i++ {
				facts = append(facts, fact("right_fact", "s1", fmt.Sprintf("r-%05d", i), nil))
			}
			return p, facts
		}

		smallPack, smallFacts := makePack(smallCount)
		largePack, largeFacts := makePack(largeCount)

		// Warm up once, then measure median of 3 runs at N and 8N so a single
		// GC pause cannot skew the scaling ratio.
		_ = mustEvaluate(t, smallPack, smallFacts)
		measureMedian := func(p pack.Pack, facts []evaluator.Fact) (time.Duration, evaluator.Result) {
			var durs [3]time.Duration
			var last evaluator.Result
			for i := range durs {
				start := time.Now()
				last = mustEvaluate(t, p, facts)
				durs[i] = time.Since(start)
			}
			slices.Sort(durs[:])
			return durs[1], last
		}

		smallDur, _ := measureMedian(smallPack, smallFacts)
		largeDur, res := measureMedian(largePack, largeFacts)

		d := decisionByLeft(t, res, "l1")
		if d.State != model.CandidateStateConflict || d.Reason != evaluator.ReasonMaxMatches {
			t.Fatalf("decision = %s/%s, want conflict/max_matches", d.State, d.Reason)
		}
		if len(d.CompetingWith) != 3 {
			t.Fatalf("CompetingWith = %v (len %d), want bounded len 3", d.CompetingWith, len(d.CompetingWith))
		}
		if n := len(intentsOfKind(res, evaluator.IntentAdmissionDecision)); n != 1 {
			t.Fatalf("admission_decision intents = %d, want 1", n)
		}
		// 8x input growth takes ~8x time in O(k) and ~64x time in O(k^2).
		// Cap at 20x (2.5x headroom above linear, >3x below quadratic).
		ratio := float64(largeDur) / float64(max(smallDur, time.Nanosecond))
		if ratio > 20.0 {
			t.Fatalf("8x bucket size scaling ratio = %.1fx (N=%d: %s, N=%d: %s), want <= 20x (linear O(k), not O(k^2))",
				ratio, smallCount, smallDur, largeCount, largeDur)
		}
	})
}

// TestEvaluateResolveTiesBoundsCompetingWith proves that a large tie group on
// one group_by key caps CompetingWith (and the admission_decision competing_with
// property) at limits.max_matches instead of allocating O(n^2) competitor lists.
func TestEvaluateResolveTiesBoundsCompetingWith(t *testing.T) {
	t.Parallel()

	const (
		groupSize  = 2_000
		maxMatches = 4
	)
	for _, tc := range []struct {
		name      string
		tiePolicy pack.TiePolicy
		addLower  bool
		wantState model.CandidateState
	}{
		{"abstain_ambiguous_equal_confidence", pack.TieAbstainAmbiguous, true, model.CandidateStateAmbiguous},
		{"abstain_on_conflict", pack.TieAbstainOnConflict, false, model.CandidateStateConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rules := []pack.Rule{
				{Name: "left_key", Kind: pack.RuleKindExtractKey, Input: "left", Key: &pack.Expr{Literal: ptr("shared")}},
				{Name: "right_key", Kind: pack.RuleKindExtractKey, Input: "right", Key: &pack.Expr{Literal: ptr("shared")}},
				{Name: "join", Kind: pack.RuleKindMatch, Left: "left_key", Index: "by_shared", MaxMatches: ptr(maxMatches)},
				{
					Name:          "admit_top",
					Kind:          pack.RuleKindAdmit,
					Match:         "join",
					When:          &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}},
					Confidence:    ptr(0.9),
					MinConfidence: ptr(0.8),
					GroupBy:       &pack.Expr{Literal: ptr("one-group")},
				},
			}
			if tc.addLower {
				rules = append(rules, pack.Rule{
					Name:          "admit_lower",
					Kind:          pack.RuleKindAdmit,
					Match:         "join",
					When:          &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}},
					Confidence:    ptr(0.85),
					MinConfidence: ptr(0.8),
					GroupBy:       &pack.Expr{Literal: ptr("one-group")},
				})
			}
			p := pack.Pack{
				APIVersion:   "correlation-pack/v1",
				Metadata:     pack.Metadata{Name: "bounded-tie-group", Version: "1.0.0", Domain: "test"},
				TiePolicy:    tc.tiePolicy,
				TruthCeiling: pack.TruthLevelDerived,
				Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: groupSize + 10, MaxForEach: 4, MaxMatches: maxMatches, MaxIntents: groupSize*2 + 10},
				Inputs: []pack.Input{
					{Name: "left", FactKind: "left_fact", Scope: pack.ScopeCross},
					{Name: "right", FactKind: "right_fact", Scope: pack.ScopeCross},
				},
				Indexes: []pack.Index{
					{Name: "by_shared", Rule: "right_key", ConflictPolicy: pack.ConflictFirstWriterWins},
				},
				Rules:      rules,
				Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
			}
			facts := make([]evaluator.Fact, 0, groupSize+1)
			facts = append(facts, fact("right_fact", "s1", "r1", nil))
			for i := 0; i < groupSize; i++ {
				facts = append(facts, fact("left_fact", "s1", fmt.Sprintf("l-%04d", i), nil))
			}

			res := mustEvaluate(t, p, facts)
			for _, d := range res.Decisions {
				if len(d.CompetingWith) != maxMatches {
					t.Fatalf("decision %s (%s) CompetingWith len = %d, want bounded %d", d.ID, d.State, len(d.CompetingWith), maxMatches)
				}
				if slices.Contains(d.CompetingWith, d.ID) {
					t.Fatalf("decision %s lists itself in CompetingWith", d.ID)
				}
				if !slices.IsSorted(d.CompetingWith) {
					t.Fatalf("decision %s CompetingWith is not sorted: %v", d.ID, d.CompetingWith)
				}
				if d.Rule == "admit_top" && d.State != tc.wantState {
					t.Fatalf("decision %s state = %q, want %q", d.ID, d.State, tc.wantState)
				}
				if d.Rule == "admit_lower" && d.State != model.CandidateStateSuperseded {
					t.Fatalf("lower-confidence decision %s state = %q, want superseded", d.ID, d.State)
				}
			}
			for _, in := range intentsOfKind(res, evaluator.IntentAdmissionDecision) {
				parts := strings.Split(in.Properties["competing_with"], ",")
				if len(parts) != maxMatches {
					t.Fatalf("intent %s competing_with has %d entries, want bounded %d", in.ID, len(parts), maxMatches)
				}
			}
		})
	}
}

// TestEvaluateFailsFastOnIntentLimitBeforeMaterializingRecords proves that a
// legal pack whose for_each fan-out exceeds limits.max_intents returns
// ErrIntentLimit during extraction/admission instead of materializing hundreds
// of thousands of records and decisions first.
func TestEvaluateFailsFastOnIntentLimitBeforeMaterializingRecords(t *testing.T) {
	const (
		factCount   = 2_000
		tagsPerFact = 200 // 400,000 records if materialized without early bound
		maxIntents  = 10
	)
	p := pack.Pack{
		APIVersion:   "correlation-pack/v1",
		Metadata:     pack.Metadata{Name: "early-intent-bound", Version: "1.0.0", Domain: "test"},
		TiePolicy:    pack.TieAbstainAmbiguous,
		TruthCeiling: pack.TruthLevelDerived,
		Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: factCount + 10, MaxForEach: 256, MaxMatches: 16, MaxIntents: maxIntents},
		Inputs: []pack.Input{
			{Name: "left", FactKind: "left_fact", Scope: pack.ScopeCross},
		},
		Rules: []pack.Rule{
			{
				Name:    "left_key",
				Kind:    pack.RuleKindExtractKey,
				Input:   "left",
				ForEach: &pack.ForEach{Path: "fact.attributes.tags", As: "tag", Max: 256},
				Key:     &pack.Expr{Ref: "tag"},
			},
			{Name: "join", Kind: pack.RuleKindMatch, Left: "left_key", MaxMatches: ptr(16)},
			{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
		},
		Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
	}

	tags := make([]any, tagsPerFact)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag-%03d", i)
	}
	facts := make([]evaluator.Fact, factCount)
	for i := range facts {
		facts[i] = fact("left_fact", "s1", fmt.Sprintf("f-%04d", i), map[string]any{"tags": tags})
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := evaluator.Evaluate(p, facts)
	runtime.ReadMemStats(&after)

	if !errors.Is(err, evaluator.ErrIntentLimit) {
		t.Fatalf("Evaluate() error = %v, want %v", err, evaluator.ErrIntentLimit)
	}
	allocatedMB := float64(after.TotalAlloc-before.TotalAlloc) / (1024 * 1024)
	if allocatedMB > 50 {
		t.Fatalf("Evaluate() allocated %.1f MB before returning ErrIntentLimit (want <= 50 MB; records/decisions must not be fully materialized)", allocatedMB)
	}
}

// TestEvaluateBoundsIntentlessExtractRecords proves that extract_key rules with
// no admit consumer (index sources or unconsumed matches) cannot materialize
// unbounded for_each records: total extracted records fail closed with
// ErrInputLimit at pack.HardMaxRecords, both for a single rule and when
// accumulated across multiple extract_key rules in one Evaluate run.
func TestEvaluateBoundsIntentlessExtractRecords(t *testing.T) {
	t.Parallel()

	t.Run("single rule exceeding HardMaxRecords", func(t *testing.T) {
		t.Parallel()

		const (
			factCount   = 1_000
			tagsPerFact = 200 // 200,000 records > HardMaxRecords (100,000)
		)
		p := pack.Pack{
			APIVersion:   "correlation-pack/v1",
			Metadata:     pack.Metadata{Name: "bounded-intentless-extract", Version: "1.0.0", Domain: "test"},
			TiePolicy:    pack.TieAbstainAmbiguous,
			TruthCeiling: pack.TruthLevelDerived,
			Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: factCount + 10, MaxForEach: 256, MaxMatches: 16, MaxIntents: 100},
			Inputs: []pack.Input{
				{Name: "small", FactKind: "small_fact", Scope: pack.ScopeCross},
				{Name: "big", FactKind: "big_fact", Scope: pack.ScopeCross},
			},
			Indexes: []pack.Index{
				{Name: "by_tag", Rule: "big_key", ConflictPolicy: pack.ConflictMarkAmbiguous},
			},
			Rules: []pack.Rule{
				{Name: "small_key", Kind: pack.RuleKindExtractKey, Input: "small", Key: &pack.Expr{Ref: "fact.id"}},
				{
					Name:    "big_key",
					Kind:    pack.RuleKindExtractKey,
					Input:   "big",
					ForEach: &pack.ForEach{Path: "fact.attributes.tags", As: "tag", Max: 256},
					Key:     &pack.Expr{Ref: "tag"},
				},
				{Name: "join", Kind: pack.RuleKindMatch, Left: "small_key", Index: "by_tag", MaxMatches: ptr(4)},
				{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
			},
			Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
		}

		tags := make([]any, tagsPerFact)
		for i := range tags {
			tags[i] = fmt.Sprintf("tag-%03d", i)
		}
		facts := make([]evaluator.Fact, 0, factCount+1)
		facts = append(facts, fact("small_fact", "s1", "s-1", nil))
		for i := range factCount {
			facts = append(facts, fact("big_fact", "s1", fmt.Sprintf("b-%04d", i), map[string]any{"tags": tags}))
		}

		_, err := evaluator.Evaluate(p, facts)
		if !errors.Is(err, evaluator.ErrInputLimit) {
			t.Fatalf("Evaluate() error = %v, want %v (intentless/index extract rule must not exceed HardMaxRecords)", err, evaluator.ErrInputLimit)
		}
	})

	t.Run("cross-rule accumulation exceeding HardMaxRecords", func(t *testing.T) {
		t.Parallel()

		const (
			factCount   = 300
			tagsPerFact = 200 // 60,000 records per rule (< 100,000), 120,000 combined (> 100,000)
		)
		p := pack.Pack{
			APIVersion:   "correlation-pack/v1",
			Metadata:     pack.Metadata{Name: "bounded-cross-rule-extract", Version: "1.0.0", Domain: "test"},
			TiePolicy:    pack.TieAbstainAmbiguous,
			TruthCeiling: pack.TruthLevelDerived,
			Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: factCount*2 + 10, MaxForEach: 256, MaxMatches: 16, MaxIntents: 100},
			Inputs: []pack.Input{
				{Name: "small", FactKind: "small_fact", Scope: pack.ScopeCross},
				{Name: "big_a", FactKind: "big_fact_a", Scope: pack.ScopeCross},
				{Name: "big_b", FactKind: "big_fact_b", Scope: pack.ScopeCross},
			},
			Indexes: []pack.Index{
				{Name: "by_tag_a", Rule: "big_key_a", ConflictPolicy: pack.ConflictMarkAmbiguous},
				{Name: "by_tag_b", Rule: "big_key_b", ConflictPolicy: pack.ConflictMarkAmbiguous},
			},
			Rules: []pack.Rule{
				{Name: "small_key", Kind: pack.RuleKindExtractKey, Input: "small", Key: &pack.Expr{Ref: "fact.id"}},
				{
					Name:    "big_key_a",
					Kind:    pack.RuleKindExtractKey,
					Input:   "big_a",
					ForEach: &pack.ForEach{Path: "fact.attributes.tags", As: "tag", Max: 256},
					Key:     &pack.Expr{Ref: "tag"},
				},
				{
					Name:    "big_key_b",
					Kind:    pack.RuleKindExtractKey,
					Input:   "big_b",
					ForEach: &pack.ForEach{Path: "fact.attributes.tags", As: "tag", Max: 256},
					Key:     &pack.Expr{Ref: "tag"},
				},
				{Name: "join", Kind: pack.RuleKindMatch, Left: "small_key", Index: "by_tag_a", MaxMatches: ptr(4)},
				{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
			},
			Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
		}

		tags := make([]any, tagsPerFact)
		for i := range tags {
			tags[i] = fmt.Sprintf("tag-%03d", i)
		}
		facts := make([]evaluator.Fact, 0, factCount*2+1)
		facts = append(facts, fact("small_fact", "s1", "s-1", nil))
		for i := range factCount {
			facts = append(facts,
				fact("big_fact_a", "s1", fmt.Sprintf("a-%04d", i), map[string]any{"tags": tags}),
				fact("big_fact_b", "s1", fmt.Sprintf("b-%04d", i), map[string]any{"tags": tags}),
			)
		}

		_, err := evaluator.Evaluate(p, facts)
		if !errors.Is(err, evaluator.ErrInputLimit) {
			t.Fatalf("Evaluate() error = %v, want %v (combined records across extract_key rules must not exceed HardMaxRecords)", err, evaluator.ErrInputLimit)
		}
	})
}
