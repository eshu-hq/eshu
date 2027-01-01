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
	s3LogsToFamily               = "s3_logs_to"
	s3LogsToRelationshipType     = "LOGS_TO"
	s3LogsToResolutionMode       = "name"
	s3LogsToExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/s3logsto/ifa-s3-logs-to-family-expected-edges.json"
)

func s3LogsToExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, s3LogsToExpectedEdgesRelPath)
}

func resolveS3LogsToMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, s3LogsToFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}
	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainS3LogsToMaterialization, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled s3_logs_to pack produced zero LOGS_TO edges", odu.Name)
	}
	for index, in := range intents {
		if in.Label != s3LogsToRelationshipType {
			return false, fmt.Sprintf("odù %q: edge %d carries type %q, want %q", odu.Name, index, in.Label, s3LogsToRelationshipType)
		}
		if got := in.Properties["resolution_mode"]; got != s3LogsToResolutionMode {
			return false, fmt.Sprintf("odù %q: edge %d carries resolution_mode %q, want %q", odu.Name, index, got, s3LogsToResolutionMode)
		}
	}
	actual := s3LogsToIntentsToExpectedEdges(intents)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, s3LogsToFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: bundled s3_logs_to pack reproduces the expected %d-edge LOGS_TO set exactly across all %d registry type(s) and %d fact envelope(s)",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

func s3LogsToIntentsToExpectedEdges(intents []evaluator.Intent) []ExpectedEdge {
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
