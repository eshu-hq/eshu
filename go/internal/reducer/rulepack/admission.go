// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"fmt"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
)

// admissionState maps a pack candidate state onto the core vocabulary the
// admission_decisions_state_check constraint accepts. The pack-only states are
// folded: conflict -> ambiguous, superseded -> stale, provisional -> rejected.
// The exact pack state is preserved in DomainState and the evidence detail.
func admissionState(s model.CandidateState) (decision.AdmissionState, error) {
	switch s {
	case model.CandidateStateAdmitted:
		return decision.AdmissionStateAdmitted, nil
	case model.CandidateStateRejected, model.CandidateStateProvisional:
		return decision.AdmissionStateRejected, nil
	case model.CandidateStateAmbiguous, model.CandidateStateConflict:
		return decision.AdmissionStateAmbiguous, nil
	case model.CandidateStateStale, model.CandidateStateSuperseded:
		return decision.AdmissionStateStale, nil
	case model.CandidateStateMissingEvidence:
		return decision.AdmissionStateMissingEvidence, nil
	default:
		return "", fmt.Errorf("rule pack candidate state %q has no core admission state", s)
	}
}

// admit routes EVERY evaluator decision (admitted or not) through the core
// admission writer before any graph write, so rejected, ambiguous, stale, and
// missing-evidence outcomes stay queryable.
func (h Handler) admit(ctx context.Context, intent reducercontract.Intent, res evaluator.Result) error {
	now := h.now()
	writes := make([]decision.AdmissionDecisionWrite, 0, len(res.Decisions))
	for _, d := range res.Decisions {
		state, err := admissionState(d.State)
		if err != nil {
			return err
		}
		ad := decision.NewAdmissionDecision(h.Pack.Domain, state, string(d.State),
			intent.ScopeID, intent.GenerationID, "rule_pack", h.Pack.Pack.Metadata.Name, "decision", d.ID, now)
		ad.ConfidenceScore = d.Confidence
		ad.CanonicalWrite = decision.AdmissionCanonicalWrite{
			Eligible: state == decision.AdmissionStateAdmitted, TargetKind: "rule_pack_output", TargetID: d.Key,
		}
		// Each handle carries the scope its fact was read from, which is a
		// foreign scope for the right side of a cross_scope join.
		for _, h := range [][2]string{{d.LeftFactID, d.LeftScopeID}, {d.RightFactID, d.RightScopeID}} {
			if h[0] != "" {
				ad.SourceHandles = append(ad.SourceHandles, decision.AdmissionDecisionSourceHandle{Kind: "fact", ID: h[0], ScopeID: h[1]})
			}
		}
		detail := map[string]any{
			"pack_state": string(d.State), "reason": d.Reason, "rule": d.Rule,
			"confidence": strconv.FormatFloat(d.Confidence, 'f', -1, 64), "truth_level": string(d.TruthLevel),
			"truth_clamped": d.TruthClamped, "pack": h.Pack.Pack.Metadata.Name,
			"pack_version": h.Pack.Pack.Metadata.Version, "pack_digest": h.Pack.Digest,
			"pack_source": string(h.Pack.Source), "matched_rules": d.MatchedRules,
		}
		writes = append(writes, decision.AdmissionDecisionWrite{
			Decision: ad,
			Evidence: []decision.AdmissionDecisionEvidence{
				decision.NewAdmissionDecisionEvidence(ad, d.ID, "rule_pack_decision", detail, now),
			},
		})
	}
	return decision.WriteAdmissionDecisions(ctx, h.AdmissionWriter, writes)
}
