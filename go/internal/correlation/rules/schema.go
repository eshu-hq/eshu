// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

const (
	// MaxRulesPerPack is the hard ceiling on rules in one pack.
	MaxRulesPerPack = 64
	// MaxRuleMatches is the hard ceiling on one match rule's MaxMatches.
	MaxRuleMatches = 64
)

// RuleKind identifies a supported DSL primitive.
type RuleKind string

const (
	RuleKindExtractKey RuleKind = "extract_key"
	RuleKindMatch      RuleKind = "match"
	RuleKindRollup     RuleKind = "rollup"
	RuleKindAdmit      RuleKind = "admit"
	RuleKindDerive     RuleKind = "derive"
	RuleKindExplain    RuleKind = "explain"
)

// EvidenceField identifies one exact-match EvidenceAtom field supported by rule packs.
type EvidenceField string

const (
	EvidenceFieldSourceSystem EvidenceField = "source_system"
	EvidenceFieldEvidenceType EvidenceField = "evidence_type"
	EvidenceFieldScopeID      EvidenceField = "scope_id"
	EvidenceFieldKey          EvidenceField = "key"
	EvidenceFieldValue        EvidenceField = "value"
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

// Rule is one declarative DSL rule.
type Rule struct {
	Name     string
	Kind     RuleKind
	Priority int
	// MaxMatches bounds how many evidence atoms a match rule may count. It is
	// required (1..MaxRuleMatches) on match rules; other kinds leave it zero.
	MaxMatches int
}

// RulePack is a bounded group of correlation rules. When loaded from an
// embedded correlation-pack/v1 YAML document, Declarative holds the strictly
// decoded pack executed by the correlation evaluator.
type RulePack struct {
	Name                   string
	MinAdmissionConfidence float64
	RequiredEvidence       []EvidenceRequirement
	Rules                  []Rule
	Declarative            *pack.Pack
}

func (k RuleKind) Validate() error {
	switch k {
	case RuleKindExtractKey, RuleKindMatch, RuleKindRollup, RuleKindAdmit, RuleKindDerive, RuleKindExplain:
		return nil
	default:
		return fmt.Errorf("unknown rule kind %q", k)
	}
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

// Validate checks the rule-pack schema.
func (p RulePack) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("rule pack name must not be blank")
	}
	if !model.ConfidenceInRange(p.MinAdmissionConfidence) {
		return fmt.Errorf("min admission confidence must be a finite number within [0,1]")
	}
	if len(p.Rules) == 0 {
		return fmt.Errorf("rule pack must contain at least one rule")
	}
	if len(p.Rules) > MaxRulesPerPack {
		return fmt.Errorf("rule pack has %d rules, at most %d are allowed", len(p.Rules), MaxRulesPerPack)
	}
	requirementNames := make(map[string]struct{}, len(p.RequiredEvidence))
	for _, requirement := range p.RequiredEvidence {
		if err := requirement.Validate(); err != nil {
			return err
		}
		if _, dup := requirementNames[requirement.Name]; dup {
			return fmt.Errorf("duplicate evidence requirement name %q", requirement.Name)
		}
		requirementNames[requirement.Name] = struct{}{}
	}
	ruleNames := make(map[string]struct{}, len(p.Rules))
	for _, rule := range p.Rules {
		if strings.TrimSpace(rule.Name) == "" {
			return fmt.Errorf("rule name must not be blank")
		}
		if _, dup := ruleNames[rule.Name]; dup {
			return fmt.Errorf("duplicate rule name %q", rule.Name)
		}
		ruleNames[rule.Name] = struct{}{}
		if err := rule.Kind.Validate(); err != nil {
			return err
		}
		if rule.Priority < 0 {
			return fmt.Errorf("rule priority must be non-negative")
		}
		if rule.Kind == RuleKindMatch && (rule.MaxMatches < 1 || rule.MaxMatches > MaxRuleMatches) {
			return fmt.Errorf("match rule %q max matches must be within [1,%d]", rule.Name, MaxRuleMatches)
		}
		if rule.Kind != RuleKindMatch && rule.MaxMatches != 0 {
			return fmt.Errorf("rule %q: max matches applies only to match rules", rule.Name)
		}
	}
	if p.Declarative != nil {
		if err := p.Declarative.Validate(); err != nil {
			return fmt.Errorf("declarative correlation pack %q: %w", p.Name, err)
		}
	}
	return nil
}
