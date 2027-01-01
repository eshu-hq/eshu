// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"embed"
	"fmt"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// EmbeddedPacks holds the 14 shipped first-party correlation-pack/v1 YAML
// definitions embedded at build time.
//
//go:embed packs/*.yaml
var EmbeddedPacks embed.FS

// LoadPack reads and strictly decodes one embedded correlation-pack/v1 YAML
// file by pack name (without extension).
func LoadPack(name string) (pack.Pack, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\.") {
		return pack.Pack{}, fmt.Errorf("invalid embedded correlation pack name %q", name)
	}
	raw, err := EmbeddedPacks.ReadFile(path.Join("packs", trimmed+".yaml"))
	if err != nil {
		return pack.Pack{}, fmt.Errorf("read embedded correlation pack %q: %w", trimmed, err)
	}
	decoded, err := pack.Decode(raw)
	if err != nil {
		return pack.Pack{}, fmt.Errorf("decode embedded correlation pack %q: %w", trimmed, err)
	}
	if decoded.Metadata.Name != trimmed {
		return pack.Pack{}, fmt.Errorf("embedded correlation pack %q declares metadata.name %q", trimmed, decoded.Metadata.Name)
	}
	return decoded, nil
}

// PackToRulePack projects a validated correlation-pack/v1 Pack into a RulePack
// while preserving the decoded Declarative pack for correlation-pack/v1
// evaluation.
func PackToRulePack(p pack.Pack) (RulePack, error) {
	normalized := p.Normalized()
	if err := normalized.Validate(); err != nil {
		return RulePack{}, fmt.Errorf("validate correlation pack %q: %w", normalized.Metadata.Name, err)
	}

	var (
		minConfidence float64
		hasAdmit      bool
		required      []EvidenceRequirement
		projected     = make([]Rule, 0, len(normalized.Rules))
	)
	for i, r := range normalized.Rules {
		kind, err := mapPackRuleKind(r.Kind)
		if err != nil {
			return RulePack{}, fmt.Errorf("pack %q rule %q: %w", normalized.Metadata.Name, r.Name, err)
		}
		rule := Rule{
			Name:     r.Name,
			Kind:     kind,
			Priority: (i + 1) * 10,
		}
		if r.Kind == pack.RuleKindMatch && r.MaxMatches != nil {
			rule.MaxMatches = *r.MaxMatches
		}
		projected = append(projected, rule)

		if r.Kind == pack.RuleKindAdmit && !hasAdmit {
			hasAdmit = true
			if r.MinConfidence != nil {
				minConfidence = *r.MinConfidence
			}
			if r.When != nil {
				if selectors := extractEvidenceSelectors(*r.When); len(selectors) > 0 {
					required = append(required, EvidenceRequirement{
						Name:     normalized.Metadata.Name + "-evidence",
						MinCount: 1,
						MatchAll: selectors,
					})
				}
			}
		}
	}

	declarative := normalized
	rp := RulePack{
		Name:                   normalized.Metadata.Name,
		MinAdmissionConfidence: minConfidence,
		RequiredEvidence:       required,
		Rules:                  projected,
		Declarative:            &declarative,
	}
	if err := rp.Validate(); err != nil {
		return RulePack{}, fmt.Errorf("project correlation pack %q: %w", normalized.Metadata.Name, err)
	}
	return rp, nil
}

func mustLoadRulePack(name string) RulePack {
	p, err := LoadPack(name)
	if err != nil {
		panic(fmt.Sprintf("correlation/rules: %v", err))
	}
	rp, err := PackToRulePack(p)
	if err != nil {
		panic(fmt.Sprintf("correlation/rules: %v", err))
	}
	return rp
}

func mapPackRuleKind(k pack.RuleKind) (RuleKind, error) {
	switch k {
	case pack.RuleKindExtractKey:
		return RuleKindExtractKey, nil
	case pack.RuleKindMatch:
		return RuleKindMatch, nil
	case pack.RuleKindRollup:
		return RuleKindRollup, nil
	case pack.RuleKindAdmit:
		return RuleKindAdmit, nil
	case pack.RuleKindDerive:
		return RuleKindDerive, nil
	case pack.RuleKindExplain:
		return RuleKindExplain, nil
	default:
		return "", fmt.Errorf("unsupported pack rule kind %q", k)
	}
}

func extractEvidenceSelectors(pr pack.Predicate) []EvidenceSelector {
	switch pr.Op {
	case pack.PredAllOf:
		var out []EvidenceSelector
		for _, child := range pr.Of {
			out = append(out, extractEvidenceSelectors(child)...)
		}
		return out
	case pack.PredEquals:
		if pr.Left == nil || pr.Right == nil || pr.Right.Literal == nil {
			return nil
		}
		val := strings.TrimSpace(*pr.Right.Literal)
		if val == "" {
			return nil
		}
		switch pr.Left.Ref {
		case "left.attributes.evidence_type":
			return []EvidenceSelector{{Field: EvidenceFieldEvidenceType, Value: val}}
		case "left.attributes.evidence_key":
			return []EvidenceSelector{{Field: EvidenceFieldKey, Value: val}}
		case "left.attributes.source_system":
			return []EvidenceSelector{{Field: EvidenceFieldSourceSystem, Value: val}}
		}
	case pack.PredNotEquals, pack.PredIn, pack.PredExists, pack.PredIsTrue,
		pack.PredListEmpty, pack.PredAnyOf, pack.PredNot, pack.PredAggregate:
		return nil
	}
	return nil
}
