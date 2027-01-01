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
	s3ExternalPrincipalGrantFamily               = "s3_external_principal_grant"
	s3ExternalPrincipalGrantRelationshipType     = "GRANTS_ACCESS_TO"
	s3ExternalPrincipalGrantResolutionMode       = "bucket_name"
	s3ExternalPrincipalGrantExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/s3grant/ifa-s3-external-principal-grant-family-expected-edges.json"
)

func s3ExternalPrincipalGrantExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, s3ExternalPrincipalGrantExpectedEdgesRelPath)
}

func resolveS3ExternalPrincipalGrantMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, s3ExternalPrincipalGrantFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}
	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainS3ExternalPrincipalGrantMaterialization, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled s3_external_principal_grant pack produced zero GRANTS_ACCESS_TO edges", odu.Name)
	}
	for index, in := range intents {
		if in.Label != s3ExternalPrincipalGrantRelationshipType {
			return false, fmt.Sprintf("odù %q: edge %d carries type %q, want %q", odu.Name, index, in.Label, s3ExternalPrincipalGrantRelationshipType)
		}
		if got := in.Properties["resolution_mode"]; got != s3ExternalPrincipalGrantResolutionMode {
			return false, fmt.Sprintf("odù %q: edge %d carries resolution_mode %q, want %q", odu.Name, index, got, s3ExternalPrincipalGrantResolutionMode)
		}
	}
	actual := s3ExternalPrincipalGrantIntentsToExpectedEdges(intents)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, s3ExternalPrincipalGrantFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: bundled s3_external_principal_grant pack reproduces the expected %d-edge GRANTS_ACCESS_TO set exactly across all %d registry type(s) and %d fact envelope(s)",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

func s3ExternalPrincipalGrantIntentsToExpectedEdges(intents []evaluator.Intent) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		edges = append(edges, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   in.To,
			Properties: map[string]string{
				"grant_outcome":   in.Properties["grant_outcome"],
				"resolution_mode": in.Properties["resolution_mode"],
			},
		})
	}
	return edges
}
