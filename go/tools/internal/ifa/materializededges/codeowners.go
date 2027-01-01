// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const (
	codeownersOwnershipFamily      = "codeowners_ownership_edges"
	codeownersExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/codeowners/ifa-codeowners-family-expected-edges.json"
)

func codeownersFamilyExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, codeownersExpectedEdgesRelPath)
}

func resolveCodeownersOwnershipMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, err := LoadExpectedEdges(expectedEdgesPath, codeownersOwnershipFamily)
	if err != nil {
		return false, err.Error()
	}
	if len(expected) == 0 {
		return false, fmt.Sprintf("odù %q: codeowners expected edges %s declares no edges; an empty expected set would make the gate vacuous", odu.Name, expectedEdgesPath)
	}
	registry, err := MaterializedEdgeDomainEdgeTypes(codeownersOwnershipFamily)
	if err != nil {
		return false, err.Error()
	}
	if missing := missingCodeownersOwnershipExpectedTypes(expected, registry); len(missing) > 0 {
		return false, fmt.Sprintf("odù %q: expected-edge set does not cover all registry types, missing: %v", odu.Name, missing)
	}

	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainCodeownersOwnership, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled codeowners_ownership pack produced zero DECLARES_CODEOWNER edges", odu.Name)
	}

	actual := codeownersOwnershipIntentsToExpectedEdges(intents)
	if mismatch := compareCodeownersOwnershipExpectedEdges(odu.Name, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf("odù %q: bundled codeowners_ownership pack reproduces the expected %d-edge set exactly (by relationship_type/source/target plus the declared pattern/source_path identity) across all %d registry type(s)", odu.Name, len(expected), len(registry))
}

func codeownersOwnershipIntentsToExpectedEdges(intents []evaluator.Intent) []ExpectedEdge {
	out := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		out = append(out, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   in.To,
			Identity: map[string]string{
				"pattern":     in.Properties["pattern"],
				"source_path": in.Properties["source_path"],
			},
		})
	}
	return out
}

func missingCodeownersOwnershipExpectedTypes(expected []ExpectedEdge, registry map[string]struct{}) []string {
	present := make(map[string]struct{}, len(expected))
	for _, edge := range expected {
		present[edge.RelationshipType] = struct{}{}
	}
	var missing []string
	for edgeType := range registry {
		if _, ok := present[edgeType]; !ok {
			missing = append(missing, edgeType)
		}
	}
	sort.Strings(missing)
	return missing
}

func compareCodeownersOwnershipExpectedEdges(oduName string, expected, actual []ExpectedEdge) string {
	want := make(map[string]int, len(expected))
	got := make(map[string]int, len(actual))
	for _, edge := range expected {
		want[edge.Key()]++
	}
	for _, edge := range actual {
		got[edge.Key()]++
	}
	var missing, extra []string
	for key, count := range want {
		if got[key] < count {
			missing = append(missing, key)
		}
	}
	for key, count := range got {
		if count > want[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) == 0 && len(extra) == 0 {
		return ""
	}
	return fmt.Sprintf("odù %q: codeowners-ownership edge set does not match %d hand-derived edge(s); MISSING: %s; EXTRA: %s", oduName, len(expected), strings.Join(missing, ", "), strings.Join(extra, ", "))
}
