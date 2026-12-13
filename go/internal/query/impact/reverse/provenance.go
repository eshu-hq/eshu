// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ProvenanceResult holds fail-closed structured provenance roles plus synthesized
// repository trace paths for reverse investigation/trace responses.
type ProvenanceResult struct {
	ProvisioningRepo   map[string]any
	BuildRepo          map[string]any
	ConsumingWorkloads []map[string]any
	DerivedPaths       []map[string]any
	Truncated          bool
}

// ProvenanceFetchCeiling is the most rows one DNS target or reverse
// provenance read returns per list. A paged caller can serve rows only below
// it, so it must withhold any continuation that starts at or past it.
const ProvenanceFetchCeiling = 200

// LoadReverseProvenance queries structured provisioning_repo, build_repo, and
// consuming_workloads provenance for cloudUIDs and/or stateUIDs and optional
// direct owning_repo_id fallback, enforcing scoped access on every hop.
func LoadReverseProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	cloudUIDs []string,
	stateUIDs []string,
	dnsOwnerRepoID string,
	dnsEdgePrefix []map[string]any,
	limit int,
) (ProvenanceResult, error) {
	if limit <= 0 || limit > ProvenanceFetchCeiling {
		limit = ProvenanceFetchCeiling
	}
	var inputTruncated bool
	if len(cloudUIDs) > 200 {
		cloudUIDs = cloudUIDs[:200]
		inputTruncated = true
	}
	if len(stateUIDs) > 200 {
		stateUIDs = stateUIDs[:200]
		inputTruncated = true
	}
	roleLimit := limit + 1
	var allRows []map[string]any
	if len(cloudUIDs) > 0 && graph != nil {
		rows, err := graph.Run(ctx, ReverseProvenanceByCloudUIDsCypher, map[string]any{
			"cloud_uids": cloudUIDs,
			"role_limit": roleLimit,
		})
		if err != nil {
			return ProvenanceResult{}, err
		}
		allRows = append(allRows, rows...)
	}
	if len(stateUIDs) > 0 && graph != nil {
		rows, err := graph.Run(ctx, ReverseProvenanceByStateUIDsCypher, map[string]any{
			"state_uids": stateUIDs,
			"role_limit": roleLimit,
		})
		if err != nil {
			return ProvenanceResult{}, err
		}
		allRows = append(allRows, rows...)
	}
	if dnsOwnerRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(dnsOwnerRepoID)) {
		allRows = append(allRows, map[string]any{
			"role":            "provisioning",
			"resolution_path": "dns_owning_repo_id",
			"repo_id":         dnsOwnerRepoID,
			"rel_type":        "OWNING_REPO",
			"rel_reason":      "dns_record_owning_repo_id",
		})
	}
	res := BuildProvenanceFromRows(allRows, access, dnsEdgePrefix, limit)
	res.Truncated = res.Truncated || inputTruncated
	return res, nil
}

// BuildProvenanceFromRows filters raw provenance rows by access and constructs
// fail-closed ProvisioningRepo, BuildRepo, ConsumingWorkloads, and DerivedPaths.
func BuildProvenanceFromRows(
	rows []map[string]any,
	access querycontract.RepositoryAccessFilter,
	dnsEdgePrefix []map[string]any,
	limit int,
) ProvenanceResult {
	var provCandidates, buildCandidates []map[string]any
	var workloads []map[string]any
	provSeen := map[string]struct{}{}
	buildSeen := map[string]struct{}{}
	workloadSeen := map[string]struct{}{}
	pathByRepo := map[string]map[string]any{}
	rawCypherRoleCounts := map[string]int{}

	for _, row := range rows {
		role := querycontract.StringVal(row, "role")
		repoID := querycontract.StringVal(row, "repo_id")
		repoName := querycontract.StringVal(row, "repo_name")
		instanceRepoID := querycontract.StringVal(row, "instance_repo_id")
		resPath := querycontract.StringVal(row, "resolution_path")
		if role != "" && resPath != "dns_owning_repo_id" {
			rawCypherRoleCounts[role]++
		}

		if access.Scoped() {
			if instanceRepoID != "" && !access.AllowsRepositoryID(instanceRepoID) {
				continue
			}
			if !deployment.ImpactRepoIDAllowed(repoID, access) {
				continue
			}
		}

		switch role {
		case "provisioning":
			if repoID == "" {
				continue
			}
			key := repoID + "|" + resPath + "|" + querycontract.StringVal(row, "state_uid") + "|" + querycontract.StringVal(row, "backend_uid")
			if _, ok := provSeen[key]; !ok {
				provSeen[key] = struct{}{}
				cand := querycontract.CompactStringMap(map[string]any{
					"repo_id":                 repoID,
					"repo_name":               repoName,
					"resolution_path":         resPath,
					"cloud_uid":               querycontract.StringVal(row, "cloud_uid"),
					"terraform_state_uid":     querycontract.StringVal(row, "state_uid"),
					"terraform_state_address": querycontract.StringVal(row, "state_address"),
					"terraform_resource_name": querycontract.StringVal(row, "tf_resource_name"),
					"terraform_file_path":     querycontract.StringVal(row, "tf_file_path"),
					"terraform_backend_uid":   querycontract.StringVal(row, "backend_uid"),
				})
				cand["hops"] = hopsForProvisioningPath(resPath, dnsEdgePrefix)
				provCandidates = append(provCandidates, cand)
			}
			upsertDerivedPath(pathByRepo, repoID, repoName, hopsForProvisioningPath(resPath, dnsEdgePrefix))
		case "build":
			if repoID == "" {
				continue
			}
			imgUID := querycontract.StringVal(row, "image_uid")
			key := repoID + "|" + resPath + "|" + imgUID + "|" + querycontract.StringVal(row, "instance_id")
			if _, ok := buildSeen[key]; !ok {
				buildSeen[key] = struct{}{}
				cand := querycontract.CompactStringMap(map[string]any{
					"repo_id":               repoID,
					"repo_name":             repoName,
					"resolution_path":       resPath,
					"cloud_uid":             querycontract.StringVal(row, "cloud_uid"),
					"image_uid":             imgUID,
					"image_digest":          querycontract.StringVal(row, "image_digest"),
					"image_ref":             querycontract.StringVal(row, "image_ref"),
					"workload_id":           querycontract.StringVal(row, "workload_id"),
					"workload_instance_uid": querycontract.StringVal(row, "instance_id"),
				})
				cand["hops"] = hopsForBuildPath(resPath, dnsEdgePrefix)
				buildCandidates = append(buildCandidates, cand)
			}
			upsertDerivedPath(pathByRepo, repoID, repoName, hopsForBuildPath(resPath, dnsEdgePrefix))
		case "consuming_workload":
			if access.Scoped() && repoID == "" {
				continue
			}
			instID := querycontract.StringVal(row, "instance_id")
			wlID := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "workload_id"), instID)
			key := wlID + "|" + instID + "|" + querycontract.StringVal(row, "cloud_uid")
			if _, ok := workloadSeen[key]; !ok && wlID != "" {
				workloadSeen[key] = struct{}{}
				wEntry := querycontract.CompactStringMap(map[string]any{
					"workload_id":         wlID,
					"workload_name":       querycontract.FirstNonEmptyString(querycontract.StringVal(row, "workload_name"), querycontract.StringVal(row, "instance_name"), wlID),
					"instance_id":         instID,
					"instance_name":       querycontract.StringVal(row, "instance_name"),
					"repo_id":             repoID,
					"environment":         querycontract.StringVal(row, "instance_env"),
					"via_cloud_uid":       querycontract.StringVal(row, "cloud_uid"),
					"relationship_type":   querycontract.FirstNonEmptyString(querycontract.StringVal(row, "rel_type"), "USES"),
					"relationship_reason": querycontract.StringVal(row, "rel_reason"),
				})
				workloads = append(workloads, wEntry)
			}
			if repoID != "" {
				upsertDerivedPath(pathByRepo, repoID, repoName, hopsForConsumingWorkloadPath(dnsEdgePrefix))
			}
		}
	}

	sortCandidates(provCandidates)
	sortCandidates(buildCandidates)
	sort.Slice(workloads, func(i, j int) bool {
		return querycontract.StringVal(workloads[i], "workload_name")+"\x00"+querycontract.StringVal(workloads[i], "workload_id")+"\x00"+querycontract.StringVal(workloads[i], "instance_id") <
			querycontract.StringVal(workloads[j], "workload_name")+"\x00"+querycontract.StringVal(workloads[j], "workload_id")+"\x00"+querycontract.StringVal(workloads[j], "instance_id")
	})
	var truncated bool
	if limit > 0 {
		for _, n := range rawCypherRoleCounts {
			if n > limit {
				truncated = true
				break
			}
		}
	}
	if limit > 0 && len(workloads) > limit {
		workloads = workloads[:limit]
		truncated = true
	}

	derived := make([]map[string]any, 0, len(pathByRepo))
	for _, p := range pathByRepo {
		derived = append(derived, p)
	}
	sort.Slice(derived, func(i, j int) bool {
		di := querycontract.IntVal(derived[i], "depth")
		dj := querycontract.IntVal(derived[j], "depth")
		if di != dj {
			return di < dj
		}
		return querycontract.StringVal(derived[i], "repo_id") < querycontract.StringVal(derived[j], "repo_id")
	})
	if limit > 0 && len(derived) > limit {
		derived = derived[:limit]
		truncated = true
	}

	return ProvenanceResult{
		ProvisioningRepo:   summarizeRepoRole(provCandidates),
		BuildRepo:          summarizeRepoRole(buildCandidates),
		ConsumingWorkloads: workloads,
		DerivedPaths:       derived,
		Truncated:          truncated,
	}
}

// BuildProvenanceFromInvestigation synthesizes fail-closed ProvisioningRepo,
// BuildRepo, and ConsumingWorkloads blocks from resource-investigation inputs
// without adding extra graph round-trips for non-DNS resources.
func BuildProvenanceFromInvestigation(
	selectedRepoID string,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
	access querycontract.RepositoryAccessFilter,
) ProvenanceResult {
	var rows []map[string]any
	if selectedRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(selectedRepoID)) {
		rows = append(rows, map[string]any{
			"role":            "provisioning",
			"resolution_path": "owning_repo_id",
			"repo_id":         selectedRepoID,
		})
	}
	for _, path := range incomingPaths {
		repoID := querycontract.StringVal(path, "repo_id")
		if repoID == "" {
			continue
		}
		rows = append(rows, map[string]any{
			"role":            "provisioning",
			"resolution_path": classifyHopsResolutionPath(querycontract.MapSliceValue(path, "hops"), "incoming_repo_path"),
			"repo_id":         repoID,
			"repo_name":       querycontract.StringVal(path, "repo_name"),
		})
	}
	for _, path := range outgoingPaths {
		repoID := querycontract.StringVal(path, "repo_id")
		if repoID == "" {
			continue
		}
		role := "build"
		resPath := classifyHopsResolutionPath(querycontract.MapSliceValue(path, "hops"), "runs_image_built_from")
		if !strings.Contains(resPath, "built_from") && !strings.Contains(resPath, "runs_image") {
			role = "provisioning"
		}
		rows = append(rows, map[string]any{
			"role":            role,
			"resolution_path": resPath,
			"repo_id":         repoID,
			"repo_name":       querycontract.StringVal(path, "repo_name"),
		})
	}
	for _, w := range workloads {
		rows = append(rows, map[string]any{
			"role":            "consuming_workload",
			"resolution_path": "uses_workload_instance",
			"repo_id":         querycontract.StringVal(w, "repo_id"),
			"instance_id":     querycontract.StringVal(w, "instance_id"),
			"instance_env":    querycontract.StringVal(w, "environment"),
			"workload_id":     querycontract.StringVal(w, "workload_id"),
			"workload_name":   querycontract.StringVal(w, "workload_name"),
			"rel_type":        querycontract.StringVal(w, "relationship_type"),
			"rel_reason":      querycontract.StringVal(w, "relationship_reason"),
		})
		if buildRepoID := querycontract.StringVal(w, "build_repo_id"); buildRepoID != "" {
			rows = append(rows, map[string]any{
				"role":             "build",
				"resolution_path":  "workload_instance_runs_image_built_from",
				"repo_id":          buildRepoID,
				"repo_name":        querycontract.StringVal(w, "build_repo_name"),
				"image_uid":        querycontract.StringVal(w, "image_uid"),
				"image_digest":     querycontract.StringVal(w, "image_digest"),
				"image_ref":        querycontract.StringVal(w, "image_ref"),
				"instance_id":      querycontract.StringVal(w, "instance_id"),
				"instance_repo_id": querycontract.StringVal(w, "repo_id"),
				"workload_id":      querycontract.StringVal(w, "workload_id"),
			})
		}
		for _, bc := range querycontract.MapSliceValue(w, "build_candidates") {
			if bcRepoID := querycontract.StringVal(bc, "build_repo_id"); bcRepoID != "" {
				rows = append(rows, map[string]any{
					"role":             "build",
					"resolution_path":  "workload_instance_runs_image_built_from",
					"repo_id":          bcRepoID,
					"repo_name":        querycontract.StringVal(bc, "build_repo_name"),
					"image_uid":        querycontract.StringVal(bc, "image_uid"),
					"image_digest":     querycontract.StringVal(bc, "image_digest"),
					"image_ref":        querycontract.StringVal(bc, "image_ref"),
					"instance_id":      querycontract.StringVal(w, "instance_id"),
					"instance_repo_id": querycontract.StringVal(w, "repo_id"),
					"workload_id":      querycontract.StringVal(w, "workload_id"),
				})
			}
		}
	}
	return BuildProvenanceFromRows(rows, access, nil, len(rows)+10)
}

func summarizeRepoRole(candidates []map[string]any) map[string]any {
	if len(candidates) == 0 {
		return map[string]any{
			"status":     "unresolved",
			"candidates": []map[string]any{},
		}
	}
	distinctRepos := map[string]struct{}{}
	for _, cand := range candidates {
		if id := querycontract.StringVal(cand, "repo_id"); id != "" {
			distinctRepos[id] = struct{}{}
		}
	}
	if len(distinctRepos) > 1 {
		// Fail-closed on ambiguity: never project top-level repo_id/repo_name when multiple repos claim ownership/build.
		return map[string]any{
			"status":     "ambiguous",
			"candidates": candidates,
		}
	}
	first := candidates[0]
	out := querycontract.CompactStringMap(map[string]any{
		"status":                  "exact",
		"repo_id":                 querycontract.StringVal(first, "repo_id"),
		"repo_name":               querycontract.StringVal(first, "repo_name"),
		"resolution_path":         querycontract.StringVal(first, "resolution_path"),
		"terraform_state_uid":     querycontract.StringVal(first, "terraform_state_uid"),
		"terraform_state_address": querycontract.StringVal(first, "terraform_state_address"),
		"image_uid":               querycontract.StringVal(first, "image_uid"),
		"image_digest":            querycontract.StringVal(first, "image_digest"),
		"image_ref":               querycontract.StringVal(first, "image_ref"),
	})
	if hops, ok := first["hops"].([]map[string]any); ok && len(hops) > 0 {
		out["hops"] = hops
	}
	out["candidates"] = candidates
	return out
}

func sortCandidates(cands []map[string]any) {
	sort.Slice(cands, func(i, j int) bool {
		ki := querycontract.StringVal(cands[i], "repo_id") + "\x00" + querycontract.StringVal(cands[i], "resolution_path") + "\x00" + querycontract.StringVal(cands[i], "terraform_state_uid")
		kj := querycontract.StringVal(cands[j], "repo_id") + "\x00" + querycontract.StringVal(cands[j], "resolution_path") + "\x00" + querycontract.StringVal(cands[j], "terraform_state_uid")
		return ki < kj
	})
}

func classifyHopsResolutionPath(hops []map[string]any, fallback string) string {
	var hasApplied, hasMatches, hasTracks, hasBuilt, hasRuns bool
	for _, h := range hops {
		switch querycontract.StringVal(h, "type") {
		case "APPLIED_AS":
			hasApplied = true
		case "MATCHES_STATE":
			hasMatches = true
		case "TRACKS_STATE":
			hasTracks = true
		case "BUILT_FROM":
			hasBuilt = true
		case "RUNS_IMAGE", "AWS_lambda_function_uses_image":
			hasRuns = true
		}
	}
	switch {
	case hasApplied && hasMatches:
		return "applied_as_matches_state"
	case hasApplied && hasTracks:
		return "applied_as_tracks_state"
	case hasRuns && hasBuilt:
		return "runs_image_built_from"
	case hasBuilt:
		return "built_from"
	default:
		return fallback
	}
}

func hopsForProvisioningPath(resPath string, prefix []map[string]any) []map[string]any {
	hops := append([]map[string]any{}, prefix...)
	switch resPath {
	case "applied_as_matches_state":
		hops = append(hops,
			map[string]any{"type": "APPLIED_AS", "reason": "terraform_state_resource"},
			map[string]any{"type": "MATCHES_STATE", "reason": "terraform_resource"},
			map[string]any{"type": "CONTAINS", "reason": "repository_iac"},
		)
	case "applied_as_tracks_state":
		hops = append(hops,
			map[string]any{"type": "APPLIED_AS", "reason": "terraform_state_resource"},
			map[string]any{"type": "TRACKS_STATE", "reason": "terraform_backend"},
			map[string]any{"type": "CONTAINS", "reason": "repository_iac"},
		)
	case "matches_state":
		hops = append(hops,
			map[string]any{"type": "MATCHES_STATE", "reason": "terraform_resource"},
			map[string]any{"type": "CONTAINS", "reason": "repository_iac"},
		)
	case "tracks_state":
		hops = append(hops,
			map[string]any{"type": "TRACKS_STATE", "reason": "terraform_backend"},
			map[string]any{"type": "CONTAINS", "reason": "repository_iac"},
		)
	default:
		hops = append(hops, map[string]any{"type": "OWNING_REPO", "reason": resPath})
	}
	return hops
}

func hopsForBuildPath(resPath string, prefix []map[string]any) []map[string]any {
	hops := append([]map[string]any{}, prefix...)
	if resPath == "workload_instance_runs_image_built_from" {
		hops = append(hops, map[string]any{"type": "USES", "reason": "workload_instance"})
	}
	hops = append(hops,
		map[string]any{"type": "RUNS_IMAGE", "reason": "container_image"},
		map[string]any{"type": "BUILT_FROM", "reason": "source_repository"},
	)
	return hops
}

func hopsForConsumingWorkloadPath(prefix []map[string]any) []map[string]any {
	hops := append([]map[string]any{}, prefix...)
	hops = append(hops,
		map[string]any{"type": "USES", "reason": "workload_instance"},
		map[string]any{"type": "INSTANCE_OF", "reason": "workload"},
		map[string]any{"type": "DEFINES", "reason": "defining_repository"},
	)
	return hops
}

func upsertDerivedPath(byRepo map[string]map[string]any, repoID, repoName string, hops []map[string]any) {
	if repoID == "" {
		return
	}
	depth := len(hops)
	if existing, ok := byRepo[repoID]; ok && querycontract.IntVal(existing, "depth") <= depth {
		return
	}
	byRepo[repoID] = map[string]any{
		"repo_id":   repoID,
		"repo_name": repoName,
		"depth":     depth,
		"hops":      hops,
	}
}
