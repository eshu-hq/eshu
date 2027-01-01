// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const (
	ec2UsesProfileFamily               = "ec2_uses_profile"
	ec2UsesProfileRelationshipType     = "USES_PROFILE"
	ec2UsesProfileResolutionMode       = "arn"
	ec2UsesProfileExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/ec2usesprofile/ifa-ec2-uses-profile-family-expected-edges.json"
)

func ec2UsesProfileExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, ec2UsesProfileExpectedEdgesRelPath)
}

func resolveEC2UsesProfileMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, ec2UsesProfileFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}
	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainEC2UsesProfileMaterialization, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled ec2_uses_profile pack produced zero USES_PROFILE edges", odu.Name)
	}
	for index, in := range intents {
		if in.Label != ec2UsesProfileRelationshipType {
			return false, fmt.Sprintf("odù %q: edge %d carries type %q, want %q", odu.Name, index, in.Label, ec2UsesProfileRelationshipType)
		}
		if got := in.Properties["resolution_mode"]; got != ec2UsesProfileResolutionMode {
			return false, fmt.Sprintf("odù %q: edge %d carries resolution_mode %q, want %q", odu.Name, index, got, ec2UsesProfileResolutionMode)
		}
	}
	actual := ec2UsesProfileIntentsToExpectedEdges(intents)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, ec2UsesProfileFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: bundled ec2_uses_profile pack reproduces the expected %d-edge USES_PROFILE set exactly across all %d registry type(s) and %d fact envelope(s)",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

func ec2UsesProfileIntentsToExpectedEdges(intents []evaluator.Intent) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		edges = append(edges, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   in.To,
			Properties: map[string]string{
				"resolution_mode": in.Properties["resolution_mode"],
			},
		})
	}
	return edges
}

func evaluateBundledRulePackEdges(
	domain reducercontract.Domain,
	envelopes []facts.Envelope,
) (rulepack.CompiledPack, []evaluator.Intent, error) {
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		return rulepack.CompiledPack{}, nil, fmt.Errorf("load bundled rule packs: %w", err)
	}
	var compiled rulepack.CompiledPack
	found := false
	for _, p := range packs {
		if p.Domain == domain {
			compiled = p
			found = true
			break
		}
	}
	if !found {
		return rulepack.CompiledPack{}, nil, fmt.Errorf("bundled rule pack for domain %q not found", domain)
	}

	inputKinds := map[string]struct{}{}
	for _, in := range compiled.Pack.Inputs {
		inputKinds[in.FactKind] = struct{}{}
	}
	evalFacts := make([]evaluator.Fact, 0, len(envelopes))
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		if _, ok := inputKinds[env.FactKind]; !ok {
			continue
		}
		id := env.FactID
		if id == "" {
			id = env.StableFactKey
		}
		evalFacts = append(evalFacts, evaluator.Fact{
			ID:         id,
			Kind:       env.FactKind,
			ScopeID:    env.ScopeID,
			Attributes: env.Payload,
			TruthLevel: pack.TruthLevelDerived,
		})
	}
	res, err := evaluator.Evaluate(compiled.Pack, evalFacts)
	if err != nil {
		return compiled, nil, fmt.Errorf("evaluate rule pack %q: %w", compiled.Pack.Metadata.Name, err)
	}
	var edges []evaluator.Intent
	for _, in := range res.Intents {
		if in.Kind == evaluator.IntentEdge && in.State == model.CandidateStateAdmitted {
			edges = append(edges, in)
		}
	}
	slices.SortFunc(edges, func(a, b evaluator.Intent) int {
		if a.From != b.From {
			if a.From < b.From {
				return -1
			}
			return 1
		}
		if a.To < b.To {
			return -1
		}
		if a.To > b.To {
			return 1
		}
		return 0
	})
	return compiled, edges, nil
}
