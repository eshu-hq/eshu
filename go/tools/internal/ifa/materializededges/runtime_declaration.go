// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const (
	runtimeDeclarationFamily               = "runtime_declaration"
	runtimeDeclarationExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/runtimedeclaration/ifa-runtime-declaration-family-expected-edges.json"
)

func runtimeDeclarationExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, runtimeDeclarationExpectedEdgesRelPath)
}

func resolveRuntimeDeclarationMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(expectedEdgesPath, runtimeDeclarationFamily, odu.Name)
	if problem != "" {
		return false, problem
	}
	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainRuntimeDeclarationProjection, odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: %v", odu.Name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("odù %q: bundled runtime_declaration_projection pack produced zero DECLARES_RUNTIME edges", odu.Name)
	}
	actual := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		targetRow := map[string]any{
			"repo_id":       in.ToKeys["repo_id"],
			"relative_path": in.ToKeys["relative_path"],
			"line_number":   in.ToKeys["line_number"],
			"runtime":       in.ToKeys["runtime"],
			"order_index":   in.ToKeys["order_index"],
		}
		actual = append(actual, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   RuntimeDeclarationEntityID(targetRow),
			Properties: map[string]string{
				"raw_spec":  in.Properties["raw_spec"],
				"spec_kind": in.Properties["spec_kind"],
			},
		})
	}
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, runtimeDeclarationFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: bundled runtime_declaration_projection pack reproduces the expected %d-edge DECLARES_RUNTIME set exactly across all %d registry type(s) and %d fact envelope(s)",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

// RuntimeDeclarationEntityID renders a declaration row's five-part MERGE key
// (repo_id, relative_path, line_number, runtime, order_index) as one string.
func RuntimeDeclarationEntityID(row map[string]any) string {
	repo, _ := row["repo_id"].(string)
	path, _ := row["relative_path"].(string)
	runtime, _ := row["runtime"].(string)
	if repo == "" || path == "" || runtime == "" {
		return ""
	}
	line, lineOK := row["line_number"]
	order, orderOK := row["order_index"]
	if !lineOK || !orderOK || line == nil || order == nil {
		return ""
	}
	return fmt.Sprintf("%s|%s|%v|%s|%v", repo, path, line, runtime, order)
}
