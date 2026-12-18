// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// DerivedBuildResolutionPath names the build_repo resolution path backed by a
// static GitHub Actions `aws lambda update-function-code` deploy target
// (DERIVED_OWNED_BY match_basis workflow_lambda_deploy_target, #12978).
const DerivedBuildResolutionPath = "workflow_lambda_deploy_target"

// ApplyDerivedBuildRepos fills an unresolved build_repo from derived workflow
// deploy-target rows (repo_id, repo_name, match_key, evidence_refs,
// confidence_score). Exact container provenance always wins: a build_repo that
// is already exact or ambiguous from RUNS_IMAGE/BUILT_FROM evidence is returned
// unchanged, so derived evidence never displaces or blends with exact truth.
// The derived summary carries status and confidence "derived"; more than one
// distinct granted repository fails closed as ambiguous with no top-level
// repo_id.
func ApplyDerivedBuildRepos(
	prov ProvenanceResult,
	derived []map[string]any,
	access querycontract.RepositoryAccessFilter,
) ProvenanceResult {
	if len(derived) == 0 {
		return prov
	}
	if status := querycontract.StringVal(prov.BuildRepo, "status"); status != "" && status != "unresolved" {
		return prov
	}
	candidates := make([]map[string]any, 0, len(derived))
	seen := map[string]struct{}{}
	for _, row := range derived {
		repoID := querycontract.StringVal(row, "repo_id")
		if repoID == "" || !deployment.ImpactRepoIDAllowed(repoID, access) {
			continue
		}
		if _, dup := seen[repoID]; dup {
			continue
		}
		seen[repoID] = struct{}{}
		candidate := querycontract.CompactStringMap(map[string]any{
			"repo_id":         repoID,
			"repo_name":       querycontract.StringVal(row, "repo_name"),
			"resolution_path": DerivedBuildResolutionPath,
			"confidence":      "derived",
			"match_key":       querycontract.StringVal(row, "match_key"),
		})
		if refs := querycontract.StringSliceVal(row, "evidence_refs"); len(refs) > 0 {
			candidate["evidence_refs"] = refs
		}
		if score := row["confidence_score"]; score != nil {
			candidate["confidence_score"] = score
		}
		candidate["hops"] = derivedBuildHops()
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		return prov
	}
	sort.Slice(candidates, func(i, j int) bool {
		return querycontract.StringVal(candidates[i], "repo_id") < querycontract.StringVal(candidates[j], "repo_id")
	})
	if len(candidates) > 1 {
		prov.BuildRepo = map[string]any{
			"status":     "ambiguous",
			"confidence": "derived",
			"candidates": candidates,
		}
		return prov
	}
	first := candidates[0]
	summary := querycontract.CompactStringMap(map[string]any{
		"status":          "derived",
		"confidence":      "derived",
		"repo_id":         querycontract.StringVal(first, "repo_id"),
		"repo_name":       querycontract.StringVal(first, "repo_name"),
		"resolution_path": DerivedBuildResolutionPath,
		"match_key":       querycontract.StringVal(first, "match_key"),
	})
	if refs, ok := first["evidence_refs"].([]string); ok && len(refs) > 0 {
		summary["evidence_refs"] = refs
	}
	if score := first["confidence_score"]; score != nil {
		summary["confidence_score"] = score
	}
	summary["hops"] = derivedBuildHops()
	summary["candidates"] = candidates
	prov.BuildRepo = summary
	return prov
}

func derivedBuildHops() []map[string]any {
	return []map[string]any{
		{"type": "DERIVED_OWNED_BY", "reason": DerivedBuildResolutionPath},
	}
}
