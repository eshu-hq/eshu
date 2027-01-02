// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admission

import (
	"fmt"
	"strings"
)

// EvidenceField identifies one exact-match EvidenceAtom field supported by
// structural admission requirements.
type EvidenceField string

// Supported EvidenceAtom fields matched by EvidenceSelector.
const (
	// EvidenceFieldSourceSystem matches EvidenceAtom.SourceSystem.
	EvidenceFieldSourceSystem EvidenceField = "source_system"
	// EvidenceFieldEvidenceType matches EvidenceAtom.EvidenceType.
	EvidenceFieldEvidenceType EvidenceField = "evidence_type"
	// EvidenceFieldScopeID matches EvidenceAtom.ScopeID.
	EvidenceFieldScopeID EvidenceField = "scope_id"
	// EvidenceFieldKey matches EvidenceAtom.Key.
	EvidenceFieldKey EvidenceField = "key"
	// EvidenceFieldValue matches EvidenceAtom.Value.
	EvidenceFieldValue EvidenceField = "value"
)

// EvidenceSelector matches one EvidenceAtom field to one exact value.
type EvidenceSelector struct {
	Field EvidenceField
	Value string
}

// EvidenceRequirement requires a bounded number of atoms to satisfy all selectors.
type EvidenceRequirement struct {
	Name     string
	MinCount int
	MatchAll []EvidenceSelector
}

// Validate checks the supported EvidenceAtom fields for exact-match admission requirements.
func (f EvidenceField) Validate() error {
	switch f {
	case EvidenceFieldSourceSystem, EvidenceFieldEvidenceType, EvidenceFieldScopeID, EvidenceFieldKey, EvidenceFieldValue:
		return nil
	default:
		return fmt.Errorf("unknown evidence field %q", f)
	}
}

// Validate checks one exact-match EvidenceAtom selector.
func (s EvidenceSelector) Validate() error {
	if err := s.Field.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(s.Value) == "" {
		return fmt.Errorf("evidence selector value must not be blank")
	}
	return nil
}

// Validate checks one bounded structural requirement.
func (r EvidenceRequirement) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("evidence requirement name must not be blank")
	}
	if r.MinCount <= 0 {
		return fmt.Errorf("evidence requirement min count must be positive")
	}
	if len(r.MatchAll) == 0 {
		return fmt.Errorf("evidence requirement must contain at least one selector")
	}
	for _, selector := range r.MatchAll {
		if err := selector.Validate(); err != nil {
			return err
		}
	}
	return nil
}
