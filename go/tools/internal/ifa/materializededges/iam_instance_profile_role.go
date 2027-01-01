// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const (
	iamInstanceProfileRoleFamily               = "iam_instance_profile_role"
	iamInstanceProfileRoleRelationshipType     = "HAS_ROLE"
	iamInstanceProfileRoleExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/iaminstanceprofilerole/ifa-iam-instance-profile-role-family-expected-edges.json"
)

func iamInstanceProfileRoleExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, iamInstanceProfileRoleExpectedEdgesRelPath)
}

func resolveIAMInstanceProfileRoleMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, iamInstanceProfileRoleFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}
	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	compiled, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainIAMInstanceProfileRoleMaterialization, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled iam_instance_profile_role pack produced zero HAS_ROLE edges", odu.Name)
	}
	for index, in := range intents {
		if in.Label != iamInstanceProfileRoleRelationshipType {
			return false, fmt.Sprintf("odù %q: edge %d carries type %q, want %q", odu.Name, index, in.Label, iamInstanceProfileRoleRelationshipType)
		}
	}
	actual := iamInstanceProfileRoleIntentsToExpectedEdges(intents, compiled.EvidenceSource)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, iamInstanceProfileRoleFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: bundled iam_instance_profile_role pack reproduces the expected %d-edge HAS_ROLE set exactly across all %d registry type(s) and %d fact envelope(s)",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

func iamInstanceProfileRoleIntentsToExpectedEdges(intents []evaluator.Intent, evidenceSource string) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		props := map[string]string{
			"evidence_source": evidenceSource,
		}
		if mode := in.Properties["resolution_mode"]; mode != "" {
			props["resolution_mode"] = mode
		}
		edges = append(edges, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   in.To,
			Properties:       props,
		})
	}
	return edges
}
