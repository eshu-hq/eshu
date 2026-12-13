// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact //nolint:dirgate // Handler methods stay in impact; deployment/ holds non-method helpers only (#6818).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const deploymentConfigInfluenceCapability = "platform_impact.deployment_config_influence"

// Fixed failure bodies for the deployment config influence route. The backend
// error goes to the request span, never the body (#7674).
const (
	deploymentConfigInfluenceQueryFailedMessage      = "deployment config influence query failed"
	deploymentConfigInfluenceEnrichmentFailedMessage = "deployment config influence enrichment failed"
)

type deploymentConfigInfluenceRequest struct {
	ServiceName string `json:"service_name"`
	WorkloadID  string `json:"workload_id"`
	Environment string `json:"environment"`
	Limit       int    `json:"limit"`
	Offset      int    `json:"offset"`
}

func (h *Handler) investigateDeploymentConfigInfluence(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), deploymentConfigInfluenceCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"deployment configuration influence requires authoritative platform truth",
			"unsupported_capability",
			deploymentConfigInfluenceCapability,
			h.profile(),
			querycontract.RequiredProfile(deploymentConfigInfluenceCapability),
		)
		return
	}

	var req deploymentConfigInfluenceRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ServiceName = strings.TrimSpace(req.ServiceName)
	req.WorkloadID = strings.TrimSpace(req.WorkloadID)
	req.Environment = strings.TrimSpace(req.Environment)
	if req.ServiceName == "" && req.WorkloadID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "service_name or workload_id is required")
		return
	}
	if err := validateImpactOffset(req.Offset); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	selector := req.ServiceName
	if selector == "" {
		selector = req.WorkloadID
	}
	ctx, err := h.traceContext().FetchServiceTraceContext(r.Context(), h.Neo4j, h.Content, h.Logger, h.Instruments, selector, TraceEnrichmentConfig{MaxDepth: 4})
	if err != nil {
		if errors.Is(err, deployment.ErrAmbiguousWorkloadSelector) {
			querycontract.WriteError(w, http.StatusConflict, err.Error())
			return
		}
		if querycontract.WriteWorkloadSelectorOverflow(w, err) {
			return
		}
		if tracing.WriteGraphReadError(w, r, err, deploymentConfigInfluenceCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, deploymentConfigInfluenceQueryFailedMessage)
		return
	}
	if ctx == nil {
		deployment.WriteServiceNotFound(w, r, deploymentConfigInfluenceCapability, selector, h.Content)
		return
	}
	if workloadID := querycontract.SafeStr(ctx, "id"); workloadID != "" {
		if err := h.enrichDeploymentConfigInfluenceContext(r.Context(), ctx); err != nil {
			if tracing.WriteGraphReadError(w, r, err, deploymentConfigInfluenceCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, deploymentConfigInfluenceEnrichmentFailedMessage)
			return
		}
	}

	querycontract.WriteSuccess(
		w,
		r,
		http.StatusOK,
		buildDeploymentConfigInfluenceResponse(req, ctx),
		querycontract.BuildTruthEnvelope(h.profile(), deploymentConfigInfluenceCapability, querycontract.TruthBasisHybrid, "resolved from service deployment evidence, topology, and runtime artifacts"),
	)
}

func (h *Handler) enrichDeploymentConfigInfluenceContext(ctx context.Context, workload map[string]any) error {
	workloadID := querycontract.SafeStr(workload, "id")
	repoID := querycontract.SafeStr(workload, "repo_id")
	sourceCh := make(chan deploymentConfigSourcesResult, 1)
	k8sCh := make(chan deploymentConfigK8sResult, 1)

	go func() {
		result, err := h.FetchDeploymentSourceResult(ctx, workloadID, repoID)
		sourceCh <- deploymentConfigSourcesResult{result: result, err: err}
	}()
	go func() {
		result, err := h.FetchK8sResourceResult(ctx, repoID, querycontract.SafeStr(workload, "name"))
		k8sCh <- deploymentConfigK8sResult{result: result, err: err}
	}()

	sourceResult := <-sourceCh
	k8sResult := <-k8sCh
	if sourceResult.err != nil {
		return fmt.Errorf("query deployment sources: %w", sourceResult.err)
	}
	if k8sResult.err != nil {
		return fmt.Errorf("query k8s resources: %w", k8sResult.err)
	}
	// #5167 W3: the anchor workload is already bound to the caller's grant
	// (fetchServiceTraceContext), but deployment sources name OTHER
	// repositories (DEPLOYS_FROM edges can cross tenants), so they are bound to
	// the grant here before feeding the influencing-repositories and gitops
	// enrichment below.
	sourceResult.result.rows = deployment.FilterRowsByRepoIDForAccess(sourceResult.result.rows, querycontract.RepositoryAccessFilterFromContext(ctx))
	controllerEntities, deploymentRepoK8s, _, deploymentRepoLowerBound, err := h.FetchDeploymentSourceGitOps(ctx, querycontract.SafeStr(workload, "name"), repoID, sourceResult.result.rows)
	if err != nil {
		return fmt.Errorf("query deployment source gitops evidence: %w", err)
	}
	k8sResult.result = boundedK8sResourceResult(
		k8sResult.result.candidates,
		k8sResult.result.contentLowerBound,
		deploymentRepoK8s,
		deploymentRepoLowerBound,
		k8sResult.result.selectCandidatePoolTruncated,
	)
	workload["deployment_sources"] = sourceResult.result.rows
	workload["deployment_source_limits"] = sourceResult.result.limits
	workload["k8s_resources"] = k8sResult.result.rows
	workload["k8s_resource_limits"] = k8sResult.result.limits
	workload["image_refs"] = k8sResult.result.imageRefs
	workload["controller_entities"] = controllerEntities
	return nil
}

type deploymentConfigSourcesResult struct {
	result deploymentSourceResult
	err    error
}

type deploymentConfigK8sResult struct {
	result k8sResourceResult
	err    error
}

func buildDeploymentConfigInfluenceResponse(req deploymentConfigInfluenceRequest, workload map[string]any) map[string]any {
	limit := normalizeDeploymentConfigInfluenceLimit(req.Limit)
	serviceName := querycontract.CanonicalServiceName(querycontract.FirstNonEmptyString(req.ServiceName, req.WorkloadID), workload)
	environment := strings.TrimSpace(req.Environment)
	artifacts := deploymentConfigArtifactsForEnvironment(querycontract.MapSliceValue(querycontract.MapValue(workload, "deployment_evidence"), "artifacts"), environment)
	deploymentSources := querycontract.MapSliceValue(workload, "deployment_sources")
	k8sResources := querycontract.MapSliceValue(workload, "k8s_resources")
	controllerEntities := querycontract.MapSliceValue(workload, "controller_entities")
	imageRefs := querycontract.StringSliceVal(workload, "image_refs")

	valuesLayers := filterDeploymentConfigRows(artifacts, deploymentConfigValuesLayer)
	imageTagSources := filterDeploymentConfigRows(artifacts, deploymentConfigImageTag)
	resourceLimitSources := filterDeploymentConfigRows(artifacts, deploymentConfigResourceLimit)
	runtimeSettingSources := filterDeploymentConfigRows(artifacts, deploymentConfigRuntimeSetting)
	if len(imageTagSources) == 0 {
		imageTagSources = imageReferenceRows(imageRefs)
	}
	renderedTargets := renderedDeploymentConfigTargets(k8sResources, controllerEntities, environment)
	influencingRepos := deploymentConfigInfluencingRepositories(workload, deploymentSources, artifacts)
	readFirstFiles := deploymentConfigReadFirstFiles(artifacts)
	if len(readFirstFiles) == 0 {
		readFirstFiles = deploymentConfigReadFirstFiles(valuesLayers)
	}

	deploymentSourceLimits, k8sResourceLimits := querycontract.MapValue(workload, "deployment_source_limits"), querycontract.MapValue(workload, "k8s_resource_limits")
	upstreamTruncated, upstreamLowerBound := deploymentConfigCoverageBounds(deploymentSourceLimits, k8sResourceLimits)
	// The story and limitations describe the first page on every page, so a
	// later offset page never reports an empty section as missing evidence.
	story := deploymentConfigStory(serviceName, environment, firstDeploymentConfigPage(valuesLayers, limit), firstDeploymentConfigPage(imageTagSources, limit),
		firstDeploymentConfigPage(runtimeSettingSources, limit), firstDeploymentConfigPage(resourceLimitSources, limit), firstDeploymentConfigPage(renderedTargets, limit))
	limitations := deploymentConfigLimitations(environment, artifacts, valuesLayers, renderedTargets, deploymentSourceLimits, k8sResourceLimits)
	pager := impactSectionPager{offset: req.Offset, limit: limit}
	valuesLayers = pager.page(valuesLayers, false)
	imageTagSources = pager.page(imageTagSources, false)
	resourceLimitSources = pager.page(resourceLimitSources, false)
	runtimeSettingSources = pager.page(runtimeSettingSources, false)
	renderedTargets = pager.page(renderedTargets, false)
	influencingRepos = pager.page(influencingRepos, false)
	readFirstFiles = pager.page(readFirstFiles, false)
	truncated := upstreamTruncated || pager.hasMore

	resp := map[string]any{
		"service_name":             serviceName,
		"workload_id":              querycontract.SafeStr(workload, "id"),
		"environment":              environment,
		"subject":                  deploymentConfigSubject(workload, serviceName, environment),
		"story":                    story,
		"influencing_repositories": influencingRepos,
		"values_layers":            valuesLayers,
		"image_tag_sources":        imageTagSources,
		"runtime_setting_sources":  runtimeSettingSources,
		"resource_limit_sources":   resourceLimitSources,
		"rendered_targets":         renderedTargets,
		"read_first_files":         readFirstFiles,
		"recommended_next_calls":   deploymentConfigNextCalls(readFirstFiles, serviceName, environment),
		"limitations":              limitations,
		"deployment_source_limits": deploymentSourceLimits,
		"k8s_resource_limits":      k8sResourceLimits,
		"coverage": map[string]any{
			"query_shape":                   "deployment_config_influence_story",
			"limit":                         limit,
			"truncated":                     truncated,
			"observed_count_is_lower_bound": upstreamLowerBound,
			"artifact_candidate_count":      len(artifacts),
			"deployment_source_count":       len(deploymentSources),
			"rendered_target_count":         len(renderedTargets),
			"environment":                   environment,
			"portable_file_handles":         len(readFirstFiles),
			"uses_file_content_payloads":    false,
		},
	}
	attachImpactPagination(resp, pager.returned, limit, req.Offset, pager.hasMore)
	return resp
}

func normalizeDeploymentConfigInfluenceLimit(limit int) int {
	if limit <= 0 {
		return 25
	}
	if limit > 100 {
		return 100
	}
	return limit
}

func deploymentConfigArtifactsForEnvironment(artifacts []map[string]any, environment string) []map[string]any {
	rows := make([]map[string]any, 0, len(artifacts))
	for _, artifact := range artifacts {
		if !deploymentConfigEnvironmentMatches(artifact, environment) {
			continue
		}
		row := deploymentConfigPortableRow(artifact)
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	sortDeploymentConfigRows(rows)
	return rows
}

func deploymentConfigEnvironmentMatches(row map[string]any, environment string) bool {
	if environment == "" {
		return true
	}
	rowEnvironment := querycontract.StringVal(row, "environment")
	if rowEnvironment == "" {
		return true
	}
	return strings.EqualFold(rowEnvironment, environment)
}

func deploymentConfigPortableRow(row map[string]any) map[string]any {
	relativePath := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "relative_path"), querycontract.StringVal(row, "path"), querycontract.StringVal(row, "file_path"), querycontract.StringVal(row, "config_path"))
	relativePath = strings.TrimPrefix(relativePath, "/")
	repoID := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "source_repo_id"), querycontract.StringVal(row, "repo_id"))
	repoName := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "source_repo_name"), querycontract.StringVal(row, "repo_name"))
	result := map[string]any{}
	for _, key := range []string{"artifact_family", "evidence_kind", "matched_alias", "matched_value", "environment", "resolved_id"} {
		if value := querycontract.StringVal(row, key); value != "" {
			result[key] = value
		}
	}
	if repoID != "" {
		result["repo_id"] = repoID
	}
	if repoName != "" {
		result["repo_name"] = repoName
	}
	if relativePath != "" {
		result["relative_path"] = relativePath
	}
	if line := querycontract.IntVal(row, "start_line"); line > 0 {
		result["start_line"] = line
	}
	if line := querycontract.IntVal(row, "end_line"); line > 0 {
		result["end_line"] = line
	}
	return result
}

type deploymentConfigPredicate func(map[string]any) bool

func filterDeploymentConfigRows(rows []map[string]any, predicate deploymentConfigPredicate) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if predicate(row) {
			result = append(result, row)
		}
	}
	return result
}

func deploymentConfigValuesLayer(row map[string]any) bool {
	text := deploymentConfigSearchText(row)
	return strings.Contains(text, "helm") || strings.Contains(text, "kustom") ||
		strings.Contains(text, "argocd") || strings.Contains(text, "terraform") ||
		strings.Contains(text, "values") || strings.Contains(text, "application")
}

func deploymentConfigImageTag(row map[string]any) bool {
	text := deploymentConfigSearchText(row)
	return strings.Contains(text, "image") || strings.Contains(text, "tag")
}

func deploymentConfigResourceLimit(row map[string]any) bool {
	text := deploymentConfigSearchText(row)
	return strings.Contains(text, "resource") || strings.Contains(text, "limit") ||
		strings.Contains(text, "request") || strings.Contains(text, "cpu") ||
		strings.Contains(text, "memory")
}

func deploymentConfigRuntimeSetting(row map[string]any) bool {
	text := deploymentConfigSearchText(row)
	return strings.Contains(text, "runtime") || strings.Contains(text, "env.") ||
		strings.Contains(text, "config") || strings.Contains(text, "secret") ||
		strings.Contains(text, "replica") || strings.Contains(text, "probe") ||
		strings.Contains(text, "command") || strings.Contains(text, "args")
}

func deploymentConfigSearchText(row map[string]any) string {
	return strings.ToLower(strings.Join([]string{
		querycontract.StringVal(row, "artifact_family"),
		querycontract.StringVal(row, "evidence_kind"),
		querycontract.StringVal(row, "matched_alias"),
		querycontract.StringVal(row, "matched_value"),
		querycontract.StringVal(row, "relative_path"),
	}, " "))
}

func imageReferenceRows(imageRefs []string) []map[string]any {
	rows := make([]map[string]any, 0, len(imageRefs))
	for _, imageRef := range imageRefs {
		if imageRef == "" {
			continue
		}
		rows = append(rows, map[string]any{"image_ref": imageRef, "source": "kubernetes_resource_image"})
	}
	sortDeploymentConfigRows(rows)
	return rows
}

func renderedDeploymentConfigTargets(k8sResources []map[string]any, controllerEntities []map[string]any, environment string) []map[string]any {
	rows := make([]map[string]any, 0, len(k8sResources)+len(controllerEntities))
	for _, resource := range k8sResources {
		if !deploymentConfigEnvironmentMatches(resource, environment) {
			continue
		}
		rows = append(rows, deploymentConfigTargetRow(resource, "kubernetes_resource"))
	}
	for _, controller := range controllerEntities {
		if !deploymentConfigEnvironmentMatches(controller, environment) {
			continue
		}
		rows = append(rows, deploymentConfigTargetRow(controller, "controller"))
	}
	sortDeploymentConfigRows(rows)
	return rows
}

func deploymentConfigTargetRow(row map[string]any, source string) map[string]any {
	result := map[string]any{"source": source}
	for _, key := range []string{"id", "entity_id", "name", "entity_name", "kind", "namespace", "environment"} {
		if value := querycontract.StringVal(row, key); value != "" {
			result[key] = value
		}
	}
	return result
}

func deploymentConfigInfluencingRepositories(workload map[string]any, deploymentSources []map[string]any, artifacts []map[string]any) []map[string]any {
	seen := map[string]map[string]any{}
	addRepo := func(repoID string, repoName string, role string) {
		key := querycontract.FirstNonEmptyString(repoID, repoName)
		if key == "" {
			return
		}
		row := seen[key]
		if row == nil {
			row = map[string]any{"repo_id": repoID, "repo_name": repoName}
			seen[key] = row
		}
		querycontract.AddUniqueStringField(row, "roles", role)
	}
	addRepo(querycontract.SafeStr(workload, "repo_id"), querycontract.SafeStr(workload, "repo_name"), "service_owner")
	for _, source := range deploymentSources {
		addRepo(querycontract.StringVal(source, "repo_id"), querycontract.StringVal(source, "repo_name"), "deployment_source")
	}
	for _, artifact := range artifacts {
		addRepo(querycontract.StringVal(artifact, "repo_id"), querycontract.StringVal(artifact, "repo_name"), "configuration_artifact")
	}
	rows := make([]map[string]any, 0, len(seen))
	for _, row := range seen {
		querycontract.SortStringFields(row, "roles")
		rows = append(rows, row)
	}
	sortDeploymentConfigRows(rows)
	return rows
}

func deploymentConfigReadFirstFiles(artifacts []map[string]any) []map[string]any {
	seen := map[string]map[string]any{}
	for _, artifact := range artifacts {
		repoID := querycontract.StringVal(artifact, "repo_id")
		relativePath := querycontract.StringVal(artifact, "relative_path")
		if repoID == "" || relativePath == "" {
			continue
		}
		key := repoID + "\x00" + relativePath
		row := seen[key]
		if row == nil {
			row = map[string]any{
				"repo_id":       repoID,
				"repo_name":     querycontract.StringVal(artifact, "repo_name"),
				"relative_path": relativePath,
				"next_call":     "get_file_lines",
				"reason":        "configuration influence evidence",
			}
			seen[key] = row
		}
		if line := querycontract.IntVal(artifact, "start_line"); line > 0 {
			row["start_line"] = line
		}
		if line := querycontract.IntVal(artifact, "end_line"); line > 0 {
			row["end_line"] = line
		}
		querycontract.AddUniqueStringField(row, "evidence_kinds", querycontract.StringVal(artifact, "evidence_kind"))
	}
	rows := make([]map[string]any, 0, len(seen))
	for _, row := range seen {
		querycontract.SortStringFields(row, "evidence_kinds")
		rows = append(rows, row)
	}
	sortDeploymentConfigRows(rows)
	return rows
}

func deploymentConfigSubject(workload map[string]any, serviceName string, environment string) map[string]any {
	return map[string]any{"type": "service", "id": querycontract.SafeStr(workload, "id"), "name": serviceName, "environment": environment}
}

func deploymentConfigStory(serviceName string, environment string, valuesLayers []map[string]any, imageSources []map[string]any, runtimeSources []map[string]any, resourceSources []map[string]any, targets []map[string]any) string {
	scope := serviceName
	if environment != "" {
		scope += " in " + environment
	}
	return fmt.Sprintf("%s is influenced by %d values layer(s), %d image tag source(s), %d runtime setting source(s), and %d resource limit source(s). The trace includes %d rendered or controller target(s). Read the returned file handles first, then drill into relationship evidence for exact provenance.",
		scope, len(valuesLayers), len(imageSources), len(runtimeSources), len(resourceSources), len(targets))
}

func deploymentConfigNextCalls(readFirstFiles []map[string]any, serviceName string, environment string) []string {
	calls := []string{"trace_deployment_chain(service_name: " + serviceName + ")"}
	if environment != "" {
		calls = append(calls, "investigate_deployment_config(service_name: "+serviceName+", environment: "+environment+")")
	}
	if len(readFirstFiles) > 0 {
		first := readFirstFiles[0]
		calls = append(calls, "get_file_lines(repo_id: "+querycontract.StringVal(first, "repo_id")+", relative_path: "+querycontract.StringVal(first, "relative_path")+")")
	}
	return calls
}

func sortDeploymentConfigRows(rows []map[string]any) {
	sort.SliceStable(rows, func(i, j int) bool {
		left := querycontract.FirstNonEmptyString(querycontract.StringVal(rows[i], "repo_id"), querycontract.StringVal(rows[i], "repo_name")) + "\x00" +
			querycontract.FirstNonEmptyString(querycontract.StringVal(rows[i], "relative_path"), querycontract.StringVal(rows[i], "name"), querycontract.StringVal(rows[i], "entity_name"), querycontract.StringVal(rows[i], "image_ref"))
		right := querycontract.FirstNonEmptyString(querycontract.StringVal(rows[j], "repo_id"), querycontract.StringVal(rows[j], "repo_name")) + "\x00" +
			querycontract.FirstNonEmptyString(querycontract.StringVal(rows[j], "relative_path"), querycontract.StringVal(rows[j], "name"), querycontract.StringVal(rows[j], "entity_name"), querycontract.StringVal(rows[j], "image_ref"))
		return left < right
	})
}
