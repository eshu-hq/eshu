// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import "slices"

// contextEvidenceRowKeys are the deployment_evidence row lists the context
// routes cut to ContextStoryItemLimit. They are the same four lists the
// service story bounds in its raw evidence copy, so the two surfaces agree on
// what one page of deployment evidence holds (#7129).
var contextEvidenceRowKeys = []string{"artifacts", "delivery_paths", "delivery_workflows", "shared_config_paths"}

// capContextBudgetRows bounds the four payload families that kept the workload
// and service context responses over the MCP response budget after the
// hostname and entrypoint caps (#7129): the API surface endpoint rows, which
// the overview repeated, the deployment-evidence row lists, the infrastructure
// list, whose read bound is 5,000 rows, and the entrypoint_candidates list,
// which had no bound at all.
//
// It runs from WorkloadContextResultLimits, after every consumer of the full
// lists has read them, so the cut changes only what ships. Pre-cut totals stay
// on the existing count fields (api_surface.endpoint_count,
// deployment_evidence.artifact_count) and in deployment_evidence.raw_limits.
// Each cut, and each cut the graph read already made, is named on
// ctx["limitations"] so ContextPartialReasons promotes it to partial_reasons.
// Rows cut from deployment_evidence.artifacts stay addressable through
// evidence_index.*.resolved_ids and the get_relationship_evidence drilldown.
//
// It returns the artifact total before the cut and whether any of these
// families is truncated.
func capContextBudgetRows(ctx map[string]any) (artifactTotal int, truncated bool) {
	artifactTotal, evidenceTruncated := capContextDeploymentEvidence(ctx)
	apiTruncated := capContextAPISurface(ctx)
	infraTruncated := capContextInfrastructure(ctx)
	candidatesTruncated := capContextEntrypointCandidates(ctx)
	docsTruncated := nameContextDocumentationSpecPathCut(ctx)
	return artifactTotal, evidenceTruncated || apiTruncated || infraTruncated || candidatesTruncated || docsTruncated
}

// capContextEntrypointCandidates cuts the entrypoint_candidates list to
// ContextStoryItemLimit and names the cut with a reason of its own. The list
// holds hostname-shaped tokens kept as non-entrypoint supporting evidence, has
// no read bound, and grows with repository size: 357 rows (about 63 KB) on the
// largest QA service. The caller reports the pre-cut total as
// result_limits.entrypoint_candidate_count. It only reassigns the ctx key to a
// shorter view, so the caller's backing slice is never written.
func capContextEntrypointCandidates(ctx map[string]any) bool {
	rows := MapSliceValue(ctx, "entrypoint_candidates")
	capped, cut := CapMapRows(rows, ContextStoryItemLimit)
	if !cut {
		return false
	}
	ctx["entrypoint_candidates"] = capped
	appendContextLimitation(ctx, "entrypoint_candidates_truncated")
	return true
}

// capContextInfrastructure cuts the infrastructure list to ContextStoryItemLimit
// and names the cut with a reason of its own. The read bound is 5,000 rows, and
// the 50-row context caps never covered this list, so a service shipped up to
// 5,000 rows (about 730 KB). infrastructure_truncated is a different signal:
// it means the read itself hit that 5,000-row bound.
func capContextInfrastructure(ctx map[string]any) bool {
	rows := MapSliceValue(ctx, "infrastructure")
	capped, cut := CapMapRows(rows, ContextStoryItemLimit)
	if !cut {
		return false
	}
	ctx["infrastructure"] = capped
	appendContextLimitation(ctx, "infrastructure_rows_truncated")
	return true
}

// capContextDeploymentEvidence cuts the deployment_evidence row lists on a
// copy of the evidence map, so a map shared with a read model is never
// mutated.
func capContextDeploymentEvidence(ctx map[string]any) (artifactTotal int, truncated bool) {
	evidence := MapValue(ctx, "deployment_evidence")
	artifactTotal = len(MapSliceValue(evidence, "artifacts"))
	if len(evidence) == 0 {
		return artifactTotal, false
	}
	shaped, cutKeys := capDeploymentEvidenceKeys(evidence, contextEvidenceRowKeys)
	for _, key := range cutKeys {
		appendContextLimitation(ctx, "deployment_evidence_"+key+"_truncated")
		truncated = true
	}
	// The graph read cuts each direction at its own limit before this runs and
	// reports it as artifacts_truncated; promote that so the cut is not silent.
	if BoolVal(evidence, "artifacts_truncated") {
		appendContextLimitation(ctx, "deployment_evidence_artifacts_truncated")
		truncated = true
	}
	if len(cutKeys) > 0 {
		ctx["deployment_evidence"] = shaped
	}
	return artifactTotal, truncated
}

// traceEvidenceRowKeys are the content-derived deployment_evidence row lists
// the trace route cuts. artifacts is left to its graph read bound: the trace
// route reports it through artifact lineage, not through a 50-row preview.
var traceEvidenceRowKeys = []string{"delivery_paths", "delivery_workflows", "shared_config_paths"}

// CapDeploymentEvidenceContentRows cuts the content-derived deployment_evidence
// row lists (delivery_paths, delivery_workflows, shared_config_paths) to
// ContextStoryItemLimit on a copy, so the trace route stops shipping every row
// the content fallback built. raw_limits on the copy reports the pre-cut count
// of each cut list. It returns evidence itself, and no keys, when nothing was
// cut.
func CapDeploymentEvidenceContentRows(evidence map[string]any) (map[string]any, []string) {
	return capDeploymentEvidenceKeys(evidence, traceEvidenceRowKeys)
}

// capDeploymentEvidenceKeys cuts the named evidence row lists on a copy and
// returns the copy plus the keys it cut, in keys order. raw_limits records the
// pre-cut count per cut list, and artifacts_truncated is set when the artifact
// rows were cut.
func capDeploymentEvidenceKeys(evidence map[string]any, keys []string) (map[string]any, []string) {
	var shaped map[string]any
	var cutKeys []string
	rawLimits := map[string]any{}
	for _, key := range keys {
		rows := MapSliceValue(evidence, key)
		capped, cut := CapMapRows(rows, ContextStoryItemLimit)
		if !cut {
			continue
		}
		if shaped == nil {
			shaped = CopyMap(evidence)
		}
		shaped[key] = capped
		rawLimits[key] = map[string]any{
			"count":     len(rows),
			"limit":     ContextStoryItemLimit,
			"truncated": true,
		}
		cutKeys = append(cutKeys, key)
	}
	if shaped == nil {
		return evidence, nil
	}
	if _, cutArtifacts := rawLimits["artifacts"]; cutArtifacts {
		shaped["artifacts_truncated"] = true
	}
	shaped["raw_limits"] = rawLimits
	return shaped, cutKeys
}

// apiSurfaceStringListKeys are the api_surface string lists the content
// fallback builds from every observed spec, docs route and hostname. They had
// no bound of their own, so a repository with many specs shipped every value.
var apiSurfaceStringListKeys = []string{"hostnames", "docs_routes", "spec_paths", "spec_versions", "api_versions"}

// CapStringRows truncates rows to limit, reporting whether truncation happened.
func CapStringRows(rows []string, limit int) ([]string, bool) {
	if len(rows) <= limit {
		return rows, false
	}
	return rows[:limit:limit], true
}

// CapAPISurfaceLists cuts the api_surface string lists (hostnames, docs_routes,
// spec_paths, spec_versions, api_versions) to ContextStoryItemLimit on a copy
// of the surface and sets lists_truncated, so a map shared with a read model is
// never mutated. It returns the cut keys in list order, and surface itself when
// nothing was cut. The counts the surface already reports (spec_count and
// friends) are not rewritten.
func CapAPISurfaceLists(surface map[string]any) (map[string]any, []string) {
	var shaped map[string]any
	var cutKeys []string
	for _, key := range apiSurfaceStringListKeys {
		capped, cut := CapStringRows(StringSliceVal(surface, key), ContextStoryItemLimit)
		if !cut {
			continue
		}
		if shaped == nil {
			shaped = CopyMap(surface)
		}
		shaped[key] = capped
		cutKeys = append(cutKeys, key)
	}
	if shaped == nil {
		return surface, nil
	}
	shaped["lists_truncated"] = true
	return shaped, cutKeys
}

// CapAPISurface cuts api_surface.endpoints and the string lists to
// ContextStoryItemLimit on a copy of the surface. An endpoint cut sets
// detail_limit and detail_truncated; a list cut sets lists_truncated and names
// the lists in the returned keys. It returns surface itself when nothing was
// cut.
func CapAPISurface(surface map[string]any) (shaped map[string]any, endpointsCut bool, listKeys []string) {
	shaped = surface
	if capped, cut := CapMapRows(MapSliceValue(surface, "endpoints"), ContextStoryItemLimit); cut {
		shaped = CopyMap(surface)
		shaped["endpoints"] = capped
		shaped["detail_limit"] = ContextStoryItemLimit
		shaped["detail_truncated"] = true
		endpointsCut = true
	}
	shaped, listKeys = CapAPISurfaceLists(shaped)
	return shaped, endpointsCut, listKeys
}

// capContextAPISurface cuts api_surface.endpoints and its string lists to
// ContextStoryItemLimit and ships the endpoint rows once. deployment_overview
// carries a second copy of the same rows; it keeps the counts and names where
// the rows are. Each cut is named on ctx["limitations"]: the endpoint cut keeps
// api_surface_endpoints_truncated, and each list cut names its own list.
func capContextAPISurface(ctx map[string]any) bool {
	surface := MapValue(ctx, "api_surface")
	if len(surface) == 0 {
		return false
	}
	hasEndpoints := len(MapSliceValue(surface, "endpoints")) > 0
	shaped, endpointsCut, listKeys := CapAPISurface(surface)
	if endpointsCut || len(listKeys) > 0 {
		ctx["api_surface"] = shaped
	}
	endpointsTruncated := hasEndpoints && (endpointsCut || BoolVal(surface, "detail_truncated"))
	if endpointsTruncated {
		appendContextLimitation(ctx, "api_surface_endpoints_truncated")
	}
	for _, key := range listKeys {
		appendContextLimitation(ctx, "api_surface_"+key+"_truncated")
	}
	if hasEndpoints {
		dropContextOverviewEndpoints(ctx)
	}
	return endpointsTruncated || len(listKeys) > 0
}

// nameContextDocumentationSpecPathCut promotes the cut the service builder
// already applied to documentation_overview.api_spec_paths (it flags the
// overview with api_spec_paths_truncated) onto ctx["limitations"], so the cut
// reaches partial_reasons and result_limits.truncated. No other consumer reads
// the full list: api_spec_count carries the total.
func nameContextDocumentationSpecPathCut(ctx map[string]any) bool {
	if !BoolVal(MapValue(ctx, "documentation_overview"), "api_spec_paths_truncated") {
		return false
	}
	appendContextLimitation(ctx, "documentation_overview_api_spec_paths_truncated")
	return true
}

// dropContextOverviewEndpoints removes the endpoint rows from
// deployment_overview.api_surface. The same rows ship at the top level, where
// the cap applies to them; the overview keeps its counts and a pointer.
func dropContextOverviewEndpoints(ctx map[string]any) {
	overview := MapValue(ctx, "deployment_overview")
	overviewSurface := MapValue(overview, "api_surface")
	if _, has := overviewSurface["endpoints"]; !has {
		return
	}
	shapedSurface := CopyMap(overviewSurface)
	delete(shapedSurface, "endpoints")
	shapedSurface["endpoints_shipped_at"] = "api_surface.endpoints"
	shapedOverview := CopyMap(overview)
	shapedOverview["api_surface"] = shapedSurface
	ctx["deployment_overview"] = shapedOverview
}

// appendContextLimitation records reason on ctx["limitations"] once.
func appendContextLimitation(ctx map[string]any, reason string) {
	limitations := StringSliceVal(ctx, "limitations")
	if !slices.Contains(limitations, reason) {
		ctx["limitations"] = append(limitations, reason)
	}
}
