// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"slices"
	"sort"
)

// Context result-limits and partial-reason shaping shared by the query root
// and the handler-family subpackages (#6060 lane B5). The entity family
// moved out of package query, and a family subpackage cannot import the
// root package back without an import cycle, because root names family
// symbols in its compatibility aliases. These helpers carry no dependency
// on anything beyond the standard library, so they move without behavior
// change. Package query keeps forwarding wrappers under the original
// names, so its own callers compile unchanged.

// Deployment-artifact bound reasons (#7951). The service and workload routes
// append them to ctx["limitations"] when the deployment-artifact load stopped
// at a candidate bound, so the config rows behind deployment_evidence are a
// lower bound. They live here, not in the loader package, because this
// package folds them into result_limits.truncated and the loader package
// already imports it: one list, read by the loader, the service story fold
// and WorkloadContextResultLimits.
const (
	// DeploymentArtifactsCandidatesBudgetReachedReason names a response whose
	// config-artifact rows are a lower bound because the request candidate
	// budget ran out.
	DeploymentArtifactsCandidatesBudgetReachedReason = "deployment_artifacts_candidates_budget_reached"
	// DeploymentArtifactsRelatedFileListTruncatedReason names a response where
	// a related repository's file list returned a row past the 5,000-file
	// window.
	DeploymentArtifactsRelatedFileListTruncatedReason = "deployment_artifacts_related_file_list_truncated_at_5000"
	// DeploymentArtifactsAnchorFileListTruncatedReason names a service response
	// whose own repository file list returned a row past the 5,000-file window.
	DeploymentArtifactsAnchorFileListTruncatedReason = "deployment_artifacts_anchor_file_list_truncated_at_5000"
)

// DeploymentArtifactBoundReasons returns every limitation reason the
// deployment-artifact load can append for a candidate bound. Each one makes
// the response a lower bound, so each folds into result_limits.truncated.
// The slice is a fresh copy.
func DeploymentArtifactBoundReasons() []string {
	return []string{
		DeploymentArtifactsCandidatesBudgetReachedReason,
		DeploymentArtifactsRelatedFileListTruncatedReason,
		DeploymentArtifactsAnchorFileListTruncatedReason,
	}
}

// HasDeploymentArtifactBound reports whether limitations carries any
// deployment-artifact bound reason.
func HasDeploymentArtifactBound(limitations []string) bool {
	for _, reason := range DeploymentArtifactBoundReasons() {
		if slices.Contains(limitations, reason) {
			return true
		}
	}
	return false
}

// ContextPartialReasons promotes the context payload's limitations into an
// explicit partial_reasons array. Callers see missing or unsupported
// evidence directly instead of inferring completeness from an absent field.
// The result is always non-nil so the envelope shape is stable across
// complete and partial reads.
func ContextPartialReasons(ctx map[string]any, extra ...string) []string {
	seen := map[string]struct{}{}
	reasons := make([]string, 0)
	for _, reason := range append(StringSliceVal(ctx, "limitations"), extra...) {
		if reason == "" {
			continue
		}
		if _, ok := seen[reason]; ok {
			continue
		}
		seen[reason] = struct{}{}
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	return reasons
}

// WorkloadContextResultLimits builds the shared result_limits drilldown
// block for a workload context or story payload. The surface argument
// selects whether the drilldown handle points callers at the workload story
// or back at the workload context route.
func WorkloadContextResultLimits(ctx map[string]any, workloadID, surface string) map[string]any {
	instances := MapSliceValue(ctx, "instances")
	instanceTotal := len(instances)

	// Cap each fan-out slice in place so the payload honors the stated limit;
	// truncated then reflects an actual cut rather than claiming truncation
	// while still returning every row.
	cappedInstances, instTrunc := CapMapRows(instances, ContextStoryItemLimit)
	if instanceTotal > 0 {
		ctx["instances"] = cappedInstances
	}
	// Dependents and consumer_repositories cut through the limitation-naming
	// path (#10477): a cut past the render cap names the same family token
	// the enrichment writes when the upstream bound fires, so the story
	// (which reads the flags) and the context (which promotes the tokens via
	// ContextPartialReasons) agree on either kind of cut.
	dependentTotal, depTrunc := capContextRows(ctx, "dependents", "dependents_truncated")
	consumerTotal, conTrunc := capContextRows(ctx, "consumer_repositories", "consumer_repositories_truncated")
	// hostnames, entrypoints, and network_paths (one row per entrypoint) are
	// capped in place here, after every consumer of the full lists has run
	// (network paths, trace paths, hostname labels, and the overview counts
	// all read them during enrichment), so the cap changes only what ships
	// (#7169). The pre-cut totals are reported on result_limits and each cut
	// is named on ctx["limitations"], which ContextPartialReasons promotes to
	// partial_reasons. The story surface ships a narrative and none of these
	// arrays, so it reports the totals but neither cuts nor claims truncation
	// for lists it does not emit.
	capRows := capContextRows
	if surface == "story" {
		capRows = countContextRows
	}
	hostnameTotal, hostTrunc := capRows(ctx, "hostnames", "hostnames_truncated")
	entrypointTotal, entryTrunc := capRows(ctx, "entrypoints", "entrypoints_truncated")
	networkPathTotal, pathTrunc := capRows(ctx, "network_paths", "network_paths_truncated")
	// The API surface endpoint rows, the deployment-evidence row lists, the
	// infrastructure list and the entrypoint_candidates list get the same
	// treatment so the response stays inside the MCP budget (#7129). The story
	// surface emits none of them, so it only reports the totals. Both totals
	// are read here, before the cut.
	infrastructureTotal := len(MapSliceValue(ctx, "infrastructure"))
	entrypointCandidateTotal := len(MapSliceValue(ctx, "entrypoint_candidates"))
	artifactTotal := len(MapSliceValue(MapValue(ctx, "deployment_evidence"), "artifacts"))
	var budgetTrunc bool
	if surface != "story" {
		artifactTotal, budgetTrunc = capContextBudgetRows(ctx)
	}
	// #5720 PR #5933 review fix (Codex, query_enrichment.go:190):
	// dependents_truncated, consumer_repositories_truncated, and
	// provisioning_source_chains_truncated are set on ctx whenever the
	// provisioning-candidate, evidence-file, hostname, or consumer-search
	// reads feeding those lists hit their own bound -- a bound
	// (defaultIndirectEvidenceSearchLimit, 25) well below ContextStoryItemLimit
	// (50), so instTrunc/depTrunc/conTrunc above can never observe it. Without
	// this OR, a caller could see result_limits.truncated: false next to a
	// true dependents_truncated on this route family, the false-complete
	// signal these flags exist to prevent. buildServiceResultLimitsWithContext
	// (service/story_dossier.go) already ORs the same flags into the service
	// story result_limits; this closes the same gap for
	// GET /api/v0/workloads/{id}/context and /story.
	//
	// PR #5933 review follow-up: a fourth signal joins these three.
	// fetchWorkloadContextForOperation (entity/workload_context.go)
	// appends "infrastructure_truncated" onto ctx["limitations"] when the
	// repository's infrastructure-entity read hits
	// repositoryInfrastructureEntityLimit (repository/infrastructure.go) --
	// the same class of bound, well below ContextStoryItemLimit, that the
	// three flags above already exist to disclose. ContextPartialReasons
	// (above) already surfaces it on
	// partial_reasons by reading the same ctx["limitations"] slice; without
	// also ORing it in here, a caller could see partial_reasons contain
	// "infrastructure_truncated" right next to result_limits.truncated: false.
	//
	// #7951: the deployment-artifact candidate bounds are the fifth signal.
	// loadServiceDeploymentEvidence (service/deployment_evidence.go) appends
	// DeploymentArtifactBoundReasons to the same ctx["limitations"] slice when
	// the config-artifact load stopped at its per-request budget or at a
	// 5,000-file list window, so the deployment_evidence config rows are a
	// lower bound. The service story folds the same list in
	// buildServiceResultLimitsWithContext; this covers the service context,
	// workload context and workload story routes.
	limitations := StringSliceVal(ctx, "limitations")
	upstreamTruncated := BoolVal(ctx, "dependents_truncated") ||
		BoolVal(ctx, "consumer_repositories_truncated") ||
		BoolVal(ctx, "provisioning_source_chains_truncated") ||
		slices.Contains(limitations, "infrastructure_truncated") ||
		slices.Contains(limitations, "relationships_truncated") ||
		HasDeploymentArtifactBound(limitations)
	truncated := instTrunc || depTrunc || conTrunc || hostTrunc || entryTrunc || pathTrunc || budgetTrunc || upstreamTruncated
	drilldownTool := "get_workload_story"
	if surface == "story" {
		drilldownTool = "get_workload_context"
	}
	// Echo the indirect-evidence row bound the enrichment ran under (#10477):
	// the threaded downstream_read_limit when a route named one, else the
	// legacy default. The story result limits and the investigation coverage
	// echo the same value from the same context key.
	downstreamLimit := DefaultIndirectEvidenceSearchLimit
	if bound := IntVal(ctx, "downstream_read_limit"); bound > 0 {
		downstreamLimit = BoundedDownstreamReadLimit(bound)
	}
	return map[string]any{
		"limit":                 ContextStoryItemLimit,
		"downstream_read_limit": downstreamLimit,
		// The cap the downstream lists actually rendered under: the
		// effective read bound when explicitly requested above the
		// preview, else the 50-row limit above (#10535 follow-up to
		// #10477). Mirrors the story result limits.
		"downstream_render_limit":    EffectiveDownstreamRenderLimit(ctx, ContextStoryItemLimit),
		"ordering":                   "deterministic",
		"instance_count":             instanceTotal,
		"dependent_count":            dependentTotal,
		"consumer_count":             consumerTotal,
		"hostname_count":             hostnameTotal,
		"entrypoint_count":           entrypointTotal,
		"network_path_count":         networkPathTotal,
		"artifact_count":             artifactTotal,
		"infrastructure_count":       infrastructureTotal,
		"entrypoint_candidate_count": entrypointCandidateTotal,
		"truncated":                  truncated,
		"drilldown_basis":            "resolved_id",
		"relationship_tool":          "get_relationship_evidence",
		"drilldown_tool":             drilldownTool,
		"context_path":               "/api/v0/workloads/" + workloadID + "/context",
	}
}

// capContextRows cuts ctx[key] to ContextStoryItemLimit in place and returns
// the pre-cut total plus whether rows were dropped. On a cut it appends reason
// to ctx["limitations"] once, so the truncation reaches partial_reasons rather
// than only result_limits. A missing or empty list is left untouched.
// The downstream lists (dependents, consumer_repositories) render under the
// effective read bound when a route named an explicit downstream_read_limit
// above the preview cap, so an explicitly requested row is never discarded
// by render with no continuation (#10535 follow-up to #10477).
func capContextRows(ctx map[string]any, key, reason string) (int, bool) {
	rows := MapSliceValue(ctx, key)
	total := len(rows)
	if total == 0 {
		return 0, false
	}
	limit := ContextStoryItemLimit
	if key == "dependents" || key == "consumer_repositories" {
		limit = EffectiveDownstreamRenderLimit(ctx, ContextStoryItemLimit)
	}
	capped, cut := CapMapRows(rows, limit)
	if !cut {
		return total, false
	}
	ctx[key] = capped
	limitations := StringSliceVal(ctx, "limitations")
	if !slices.Contains(limitations, reason) {
		ctx["limitations"] = append(limitations, reason)
	}
	return total, true
}

// countContextRows returns the total for ctx[key] without cutting it or
// recording a limitation, for surfaces that do not emit the list.
func countContextRows(ctx map[string]any, key, _ string) (int, bool) {
	return len(MapSliceValue(ctx, key)), false
}
