// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admission

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
)

// Outcome records which generic admission gates a candidate satisfied.
type Outcome struct {
	MeetsConfidence bool
	MeetsStructure  bool
}

// Evaluate applies bounded confidence and exact-match evidence requirements without altering identity.
func Evaluate(candidate model.Candidate, threshold float64, requiredEvidence []EvidenceRequirement) (model.Candidate, Outcome, error) {
	if !model.ConfidenceInRange(threshold) {
		return model.Candidate{}, Outcome{}, fmt.Errorf("threshold must be a finite number within [0,1]")
	}
	if err := candidate.Validate(); err != nil {
		return model.Candidate{}, Outcome{}, err
	}
	for _, requirement := range requiredEvidence {
		if err := requirement.Validate(); err != nil {
			return model.Candidate{}, Outcome{}, err
		}
	}

	evaluated := candidate
	outcome := Outcome{
		MeetsConfidence: evaluated.Confidence >= threshold,
		MeetsStructure:  satisfiesRequirements(evaluated.Evidence, requiredEvidence),
	}
	if outcome.MeetsConfidence && outcome.MeetsStructure {
		evaluated.State = model.CandidateStateAdmitted
		return evaluated, outcome, nil
	}

	evaluated.State = model.CandidateStateRejected
	return evaluated, outcome, nil
}

func satisfiesRequirements(evidence []model.EvidenceAtom, requirements []EvidenceRequirement) bool {
	for _, requirement := range requirements {
		matches := 0
		for _, atom := range evidence {
			if matchesRequirement(atom, requirement) {
				matches++
			}
		}
		if matches < requirement.MinCount {
			return false
		}
	}
	return true
}

func matchesRequirement(atom model.EvidenceAtom, requirement EvidenceRequirement) bool {
	for _, selector := range requirement.MatchAll {
		if evidenceFieldValue(atom, selector.Field) != selector.Value {
			return false
		}
	}
	return true
}

func evidenceFieldValue(atom model.EvidenceAtom, field EvidenceField) string {
	switch field {
	case EvidenceFieldSourceSystem:
		return atom.SourceSystem
	case EvidenceFieldEvidenceType:
		return atom.EvidenceType
	case EvidenceFieldScopeID:
		return atom.ScopeID
	case EvidenceFieldKey:
		return atom.Key
	case EvidenceFieldValue:
		return atom.Value
	default:
		return ""
	}
}
