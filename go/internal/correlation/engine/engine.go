// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/admission"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

// Result is the deterministic evaluation output for one candidate.
type Result struct {
	Candidate     model.Candidate
	RulePack      string
	MatchCounts   map[string]int
	Explanation   map[string]string
	CompetingWith []string
	Intents       []evaluator.Intent
}

// Evaluation records deterministic rule ordering and candidate outcomes.
type Evaluation struct {
	OrderedRuleNames []string
	Results          []Result
}

// Evaluate applies the bounded rule pack and deterministic admission behavior.
// When rulePack carries a decoded correlation-pack/v1 Declarative pack,
// Evaluate executes the pack through pack/evaluator with full extract_key,
// match, admit, derive, explain, and abstain_ambiguous semantics. Otherwise it
// runs the legacy admission path for inline test packs.
func Evaluate(rulePack rules.RulePack, candidates []model.Candidate) (Evaluation, error) {
	if err := rulePack.Validate(); err != nil {
		return Evaluation{}, err
	}
	if rulePack.Declarative != nil {
		return evaluateDeclarative(rulePack, candidates)
	}

	orderedRules := slices.Clone(rulePack.Rules)
	slices.SortFunc(orderedRules, func(left rules.Rule, right rules.Rule) int {
		if left.Priority != right.Priority {
			return cmp.Compare(left.Priority, right.Priority)
		}
		return cmp.Compare(left.Name, right.Name)
	})

	results := make([]Result, 0, len(candidates))
	orderedRuleNames := make([]string, 0, len(orderedRules))
	for _, rule := range orderedRules {
		orderedRuleNames = append(orderedRuleNames, rule.Name)
	}

	for _, candidate := range candidates {
		evaluatedCandidate, outcome, err := admission.Evaluate(candidate, rulePack.MinAdmissionConfidence, rulePack.RequiredEvidence)
		if err != nil {
			return Evaluation{}, err
		}

		matchCounts := make(map[string]int, len(orderedRules))
		for _, rule := range orderedRules {
			if rule.Kind != rules.RuleKindMatch {
				continue
			}
			matchCounts[rule.Name] = boundedMatchCount(rule.MaxMatches, len(evaluatedCandidate.Evidence))
		}
		if evaluatedCandidate.State == model.CandidateStateRejected && !outcome.MeetsConfidence {
			evaluatedCandidate.RejectionReasons = append(evaluatedCandidate.RejectionReasons, model.RejectionReasonLowConfidence)
		}
		if evaluatedCandidate.State == model.CandidateStateRejected && !outcome.MeetsStructure {
			evaluatedCandidate.RejectionReasons = append(evaluatedCandidate.RejectionReasons, model.RejectionReasonStructuralMismatch)
		}

		results = append(results, Result{
			Candidate:   evaluatedCandidate,
			RulePack:    rulePack.Name,
			MatchCounts: matchCounts,
		})
	}

	admitWinners(results)
	sortEvaluationResults(results)

	return Evaluation{
		OrderedRuleNames: orderedRuleNames,
		Results:          results,
	}, nil
}

type indexedCandidate struct {
	candidate model.Candidate
	outcome   admission.Outcome
}

func evaluateDeclarative(rulePack rules.RulePack, candidates []model.Candidate) (Evaluation, error) {
	decl := rulePack.Declarative.Normalized()
	orderedRuleNames := make([]string, 0, len(decl.Rules))
	matchRuleNames := make([]string, 0, len(decl.Rules))
	for _, r := range decl.Rules {
		orderedRuleNames = append(orderedRuleNames, r.Name)
		if r.Kind == pack.RuleKindMatch {
			matchRuleNames = append(matchRuleNames, r.Name)
		}
	}
	if len(candidates) == 0 {
		return Evaluation{OrderedRuleNames: orderedRuleNames}, nil
	}

	// Group by CorrelationKey before batching so competing candidates for the
	// same subject are always evaluated together in one evaluator.Evaluate call.
	byKey := make(map[string][]indexedCandidate, len(candidates))
	keyOrder := make([]string, 0, len(candidates))
	for _, c := range candidates {
		_, outcome, err := admission.Evaluate(c, rulePack.MinAdmissionConfidence, rulePack.RequiredEvidence)
		if err != nil {
			return Evaluation{}, err
		}
		if _, exists := byKey[c.CorrelationKey]; !exists {
			keyOrder = append(keyOrder, c.CorrelationKey)
		}
		byKey[c.CorrelationKey] = append(byKey[c.CorrelationKey], indexedCandidate{
			candidate: c,
			outcome:   outcome,
		})
	}
	slices.Sort(keyOrder)

	maxBatch := decl.Limits.MaxIntents / 2
	if maxBatch < 1 {
		maxBatch = 1
	}

	results := make([]Result, 0, len(candidates))
	var batch []indexedCandidate
	for _, key := range keyOrder {
		group := byKey[key]
		if len(batch) > 0 && len(batch)+len(group) > maxBatch {
			batchResults, err := evaluateDeclarativeBatch(decl, rulePack, matchRuleNames, batch)
			if err != nil {
				return Evaluation{}, err
			}
			results = append(results, batchResults...)
			batch = batch[:0]
		}
		batch = append(batch, group...)
	}
	if len(batch) > 0 {
		batchResults, err := evaluateDeclarativeBatch(decl, rulePack, matchRuleNames, batch)
		if err != nil {
			return Evaluation{}, err
		}
		results = append(results, batchResults...)
	}

	sortEvaluationResults(results)
	return Evaluation{
		OrderedRuleNames: orderedRuleNames,
		Results:          results,
	}, nil
}

func evaluateDeclarativeBatch(
	decl pack.Pack,
	rulePack rules.RulePack,
	matchRuleNames []string,
	batch []indexedCandidate,
) ([]Result, error) {
	factKind := decl.Inputs[0].FactKind
	facts := make([]evaluator.Fact, 0, len(batch))
	factToIdx := make(map[string]int, len(batch))
	for i, item := range batch {
		factID := fmt.Sprintf("cand:%d:%s", i, item.candidate.ID)
		factToIdx[factID] = i
		facts = append(facts, candidateToEvaluatorFact(factID, factKind, rulePack, item.candidate, item.outcome))
	}
	evalRes, err := evaluator.Evaluate(decl, facts)
	if err != nil {
		return nil, fmt.Errorf("evaluate declarative correlation pack %q: %w", rulePack.Name, err)
	}

	intentsByDecision := make(map[string][]evaluator.Intent, len(evalRes.Decisions))
	for _, intent := range evalRes.Intents {
		intentsByDecision[intent.DecisionID] = append(intentsByDecision[intent.DecisionID], intent)
	}

	batchResults := make([]Result, len(batch))
	decisionIDByIdx := make([]string, len(batch))
	tiedGroups := make(map[string][]int)
	for _, d := range evalRes.Decisions {
		idx, ok := factToIdx[d.LeftFactID]
		if !ok {
			continue
		}
		decisionIDByIdx[idx] = d.ID
		batchResults[idx] = buildDeclarativeResult(batch[idx], rulePack.Name, matchRuleNames, d, intentsByDecision[d.ID])
		if d.State == model.CandidateStateAmbiguous && d.Reason == evaluator.ReasonTiedConfidence && d.GroupKey != "" {
			tiedGroups[d.GroupKey] = append(tiedGroups[d.GroupKey], idx)
		}
	}

	if err := resolveDeclarativeTiedGroups(
		decl,
		rulePack.Name,
		matchRuleNames,
		batch,
		facts,
		factToIdx,
		batchResults,
		decisionIDByIdx,
		tiedGroups,
	); err != nil {
		return nil, err
	}
	return batchResults, nil
}

func buildDeclarativeResult(
	item indexedCandidate,
	packName string,
	matchRuleNames []string,
	d evaluator.Decision,
	intents []evaluator.Intent,
) Result {
	cand := item.candidate
	cand.State = d.State

	if cand.State != model.CandidateStateAdmitted &&
		cand.State != model.CandidateStateAmbiguous &&
		cand.State != model.CandidateStateSuperseded {
		if !item.outcome.MeetsConfidence {
			cand.RejectionReasons = append(cand.RejectionReasons, model.RejectionReasonLowConfidence)
		}
		if !item.outcome.MeetsStructure {
			cand.RejectionReasons = append(cand.RejectionReasons, model.RejectionReasonStructuralMismatch)
		}
	}

	matchCounts := make(map[string]int, len(matchRuleNames))
	matched := d.Reason != evaluator.ReasonKeyUnresolved && d.Reason != evaluator.ReasonNoMatch
	for _, ruleName := range matchRuleNames {
		if matched && slices.Contains(d.MatchedRules, ruleName) {
			matchCounts[ruleName] = 1
		}
	}

	return Result{
		Candidate:     cand,
		RulePack:      packName,
		MatchCounts:   matchCounts,
		Explanation:   maps.Clone(d.Explanation),
		CompetingWith: slices.Clone(d.CompetingWith),
		Intents:       intents,
	}
}

// resolveDeclarativeTiedGroups mirrors TieAbstainAmbiguous with per-candidate
// confidence: a strictly higher candidate confidence wins, re-evaluates
// through pack/evaluator to emit its admitted admission_decision and derive
// intents, and supersedes lower-confidence peers; equal top confidence stays
// ambiguous with zero derive writes.
func resolveDeclarativeTiedGroups(
	decl pack.Pack,
	packName string,
	matchRuleNames []string,
	batch []indexedCandidate,
	facts []evaluator.Fact,
	factToIdx map[string]int,
	batchResults []Result,
	decisionIDByIdx []string,
	tiedGroups map[string][]int,
) error {
	if len(tiedGroups) == 0 {
		return nil
	}

	groupKeys := make([]string, 0, len(tiedGroups))
	for k := range tiedGroups {
		groupKeys = append(groupKeys, k)
	}
	slices.Sort(groupKeys)

	var winnerIndices []int
	for _, groupKey := range groupKeys {
		members := tiedGroups[groupKey]
		if len(members) < 2 {
			continue
		}
		topConf := -1.0
		for _, idx := range members {
			topConf = max(topConf, batchResults[idx].Candidate.Confidence)
		}
		var topIndices []int
		for _, idx := range members {
			if batchResults[idx].Candidate.Confidence == topConf {
				topIndices = append(topIndices, idx)
			}
		}
		topDecisionIDs := make([]string, 0, len(topIndices))
		for _, idx := range topIndices {
			if id := decisionIDByIdx[idx]; id != "" {
				topDecisionIDs = append(topDecisionIDs, id)
			}
		}
		slices.Sort(topDecisionIDs)
		boundedTop := boundCompetingIDs(topDecisionIDs, "", decl.Limits.MaxMatches)

		if len(topIndices) == 1 {
			winner := topIndices[0]
			winnerIndices = append(winnerIndices, winner)
			for _, idx := range members {
				if idx == winner {
					continue
				}
				batchResults[idx].Candidate.State = model.CandidateStateSuperseded
				batchResults[idx].Candidate.RejectionReasons = append(batchResults[idx].Candidate.RejectionReasons, model.RejectionReasonLostTieBreak)
				batchResults[idx].CompetingWith = slices.Clone(boundedTop)
				rewriteDecisionIntent(&batchResults[idx], model.CandidateStateSuperseded, evaluator.ReasonOutranked, boundedTop)
			}
			continue
		}
		for _, idx := range members {
			if batchResults[idx].Candidate.Confidence < topConf {
				batchResults[idx].Candidate.State = model.CandidateStateSuperseded
				batchResults[idx].Candidate.RejectionReasons = append(batchResults[idx].Candidate.RejectionReasons, model.RejectionReasonLostTieBreak)
				batchResults[idx].CompetingWith = slices.Clone(boundedTop)
				rewriteDecisionIntent(&batchResults[idx], model.CandidateStateSuperseded, evaluator.ReasonOutranked, boundedTop)
				continue
			}
			peers := boundCompetingIDs(topDecisionIDs, decisionIDByIdx[idx], decl.Limits.MaxMatches)
			batchResults[idx].CompetingWith = peers
			rewriteDecisionIntent(&batchResults[idx], model.CandidateStateAmbiguous, evaluator.ReasonTiedConfidence, peers)
		}
	}

	if len(winnerIndices) == 0 {
		return nil
	}

	slices.Sort(winnerIndices)
	winnerFacts := make([]evaluator.Fact, 0, len(winnerIndices))
	for _, idx := range winnerIndices {
		winnerFacts = append(winnerFacts, facts[idx])
	}
	winRes, err := evaluator.Evaluate(decl, winnerFacts)
	if err != nil {
		return fmt.Errorf("evaluate ranked winner for declarative correlation pack %q: %w", packName, err)
	}
	winIntentsByDecision := make(map[string][]evaluator.Intent, len(winRes.Decisions))
	for _, intent := range winRes.Intents {
		winIntentsByDecision[intent.DecisionID] = append(winIntentsByDecision[intent.DecisionID], intent)
	}
	for _, d := range winRes.Decisions {
		idx, ok := factToIdx[d.LeftFactID]
		if !ok {
			continue
		}
		batchResults[idx] = buildDeclarativeResult(batch[idx], packName, matchRuleNames, d, winIntentsByDecision[d.ID])
	}
	return nil
}

func boundCompetingIDs(sortedIDs []string, self string, limit int) []string {
	if limit <= 0 || len(sortedIDs) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(sortedIDs), limit))
	for _, id := range sortedIDs {
		if id == self {
			continue
		}
		out = append(out, id)
		if len(out) == limit {
			break
		}
	}
	return out
}

func rewriteDecisionIntent(res *Result, state model.CandidateState, reason string, competing []string) {
	filtered := make([]evaluator.Intent, 0, len(res.Intents))
	for _, in := range res.Intents {
		if in.Kind != evaluator.IntentAdmissionDecision {
			continue
		}
		in.State = state
		in.Label = string(state)
		props := maps.Clone(in.Properties)
		if props == nil {
			props = map[string]string{}
		}
		props["reason"] = reason
		if len(competing) > 0 {
			props["competing_with"] = strings.Join(competing, ",")
		} else {
			delete(props, "competing_with")
		}
		in.Properties = props
		filtered = append(filtered, in)
	}
	res.Intents = filtered
}

func candidateToEvaluatorFact(
	factID string,
	factKind string,
	rulePack rules.RulePack,
	candidate model.Candidate,
	outcome admission.Outcome,
) evaluator.Fact {
	scopeID := "default"
	for _, atom := range candidate.Evidence {
		if trimmed := strings.TrimSpace(atom.ScopeID); trimmed != "" {
			scopeID = trimmed
			break
		}
	}

	attrs := map[string]any{
		"correlation_key":    candidate.CorrelationKey,
		"resource_address":   candidate.CorrelationKey,
		"arn":                candidate.CorrelationKey,
		"cloud_resource_uid": candidate.CorrelationKey,
		"meets_confidence":   outcome.MeetsConfidence,
	}

	if atom, ok := findMatchingRequiredAtom(candidate.Evidence, rulePack.RequiredEvidence); ok {
		attrs["evidence_type"] = atom.EvidenceType
		attrs["evidence_key"] = atom.Key
		attrs["source_system"] = atom.SourceSystem
	} else {
		attrs["evidence_type"] = ""
		attrs["evidence_key"] = ""
	}

	for _, atom := range candidate.Evidence {
		val := strings.TrimSpace(atom.Value)
		if val == "" {
			continue
		}
		switch atom.Key {
		case "repo_id":
			setIfAbsent(attrs, "repo_id", val)
		case "deployable_unit_key":
			setIfAbsent(attrs, "deployable_unit_key", val)
		case "deployment_repo_id":
			setIfAbsent(attrs, "deployment_repo_id", val)
		case "resource_kind":
			setIfAbsent(attrs, "resource_kind", val)
		case "finding_kind":
			setIfAbsent(attrs, "finding_kind", val)
			if val == "launch_template_ami_regression" {
				attrs["finding_axis"] = "launch_template_ami_regression"
			} else {
				setIfAbsent(attrs, "finding_axis", "runtime_drift")
			}
		case "drift_kind":
			setIfAbsent(attrs, "drift_kind", val)
		}
	}
	setIfAbsent(attrs, "finding_axis", "runtime_drift")

	return evaluator.Fact{
		ID:         factID,
		Kind:       factKind,
		ScopeID:    scopeID,
		Attributes: attrs,
	}
}

func findMatchingRequiredAtom(evidence []model.EvidenceAtom, requirements []rules.EvidenceRequirement) (model.EvidenceAtom, bool) {
	if len(requirements) == 0 {
		if len(evidence) > 0 {
			return evidence[0], true
		}
		return model.EvidenceAtom{}, false
	}
	req := requirements[0]
	for _, atom := range evidence {
		matched := true
		for _, sel := range req.MatchAll {
			var got string
			switch sel.Field {
			case rules.EvidenceFieldSourceSystem:
				got = atom.SourceSystem
			case rules.EvidenceFieldEvidenceType:
				got = atom.EvidenceType
			case rules.EvidenceFieldScopeID:
				got = atom.ScopeID
			case rules.EvidenceFieldKey:
				got = atom.Key
			case rules.EvidenceFieldValue:
				got = atom.Value
			}
			if got != sel.Value {
				matched = false
				break
			}
		}
		if matched {
			return atom, true
		}
	}
	return model.EvidenceAtom{}, false
}

func setIfAbsent(m map[string]any, key string, val any) {
	if _, ok := m[key]; !ok {
		m[key] = val
	}
}

func sortEvaluationResults(results []Result) {
	slices.SortFunc(results, func(left Result, right Result) int {
		if left.Candidate.CorrelationKey != right.Candidate.CorrelationKey {
			return cmp.Compare(left.Candidate.CorrelationKey, right.Candidate.CorrelationKey)
		}
		if left.Candidate.State != right.Candidate.State {
			if left.Candidate.State == model.CandidateStateAdmitted {
				return -1
			}
			if right.Candidate.State == model.CandidateStateAdmitted {
				return 1
			}
		}
		return cmp.Compare(left.Candidate.ID, right.Candidate.ID)
	})
}

func admitWinners(results []Result) {
	winningIndexByKey := make(map[string]int)
	for idx := range results {
		candidate := results[idx].Candidate
		if candidate.State != model.CandidateStateAdmitted {
			continue
		}
		winningIndex, ok := winningIndexByKey[candidate.CorrelationKey]
		if !ok {
			winningIndexByKey[candidate.CorrelationKey] = idx
			continue
		}
		if compareCandidates(candidate, results[winningIndex].Candidate) < 0 {
			results[winningIndex].Candidate.State = model.CandidateStateRejected
			results[winningIndex].Candidate.RejectionReasons = append(results[winningIndex].Candidate.RejectionReasons, model.RejectionReasonLostTieBreak)
			winningIndexByKey[candidate.CorrelationKey] = idx
			continue
		}
		results[idx].Candidate.State = model.CandidateStateRejected
		results[idx].Candidate.RejectionReasons = append(results[idx].Candidate.RejectionReasons, model.RejectionReasonLostTieBreak)
	}
}

func compareCandidates(left model.Candidate, right model.Candidate) int {
	if left.Confidence != right.Confidence {
		return cmp.Compare(right.Confidence, left.Confidence)
	}
	return cmp.Compare(left.ID, right.ID)
}

func boundedMatchCount(maxMatches int, available int) int {
	if maxMatches <= 0 || available <= maxMatches {
		return available
	}
	return maxMatches
}
