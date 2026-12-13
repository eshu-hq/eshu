// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/impact"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/answer"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	deployedinfra "github.com/eshu-hq/eshu/go/internal/query/repository/deployed/infra"
	"github.com/eshu-hq/eshu/go/internal/truth"
)

func BuildServiceStoryResponse(serviceName string, workloadContext map[string]any) map[string]any {
	buildCtx := newServiceStoryBuildContext(workloadContext)
	cacheServiceStoryBuildContext(buildCtx)
	serviceName = canonicalServiceName(serviceName, workloadContext)
	response := make(map[string]any, 24)
	response["service_name"] = serviceName
	response["story"] = querycontract.BuildWorkloadStoryWithAPISurface(workloadContext, buildCtx.apiSurface, buildCtx.hasAPISurface)
	response["story_sections"] = buildServiceStorySectionsWithContext(buildCtx)
	response["deployment_overview"] = dropStoryOverviewEndpoints(buildServiceDeploymentOverviewWithContext(buildCtx))
	response["code_to_runtime_trace"] = buildServiceCodeToRuntimeTrace(workloadContext)
	for _, key := range []string{"documentation_overview", "support_overview", "deployed_infrastructure", "live_kubernetes", "observability", "incidents", "supply_chain_posture"} {
		if value, ok := workloadContext[key]; ok && value != nil {
			response[key] = value
		}
	}
	if ciCDEvidence := querycontract.MapValue(workloadContext, "ci_cd_evidence"); len(ciCDEvidence) > 0 {
		response["ci_cd_evidence"] = ciCDEvidence
	}
	enrichServiceStoryDossierResponseWithContext(response, buildCtx)
	response["investigation"] = buildServiceInvestigationPacketWithContext(serviceName, buildCtx, InvestigationOptions{})
	evidence.AttachEvidenceBoundaries(response, "get_service_story")
	return answer.AttachAnswerMetadata(response)
}

// dropStoryOverviewEndpoints returns the deployment overview with the endpoint
// rows removed from its api_surface copy. The story ships those rows once, at
// the top-level api_surface.endpoints; the overview keeps the counts and
// endpoints_shipped_at names where the rows are (#8798). The service and
// workload context routes shape their overview the same way. The shared
// apiSurface map is never mutated: it is copied first, and the shaped copy is
// installed on the caller's overview, which every story call builds fresh.
func dropStoryOverviewEndpoints(overview map[string]any) map[string]any {
	surface := querycontract.MapValue(overview, "api_surface")
	if _, has := surface["endpoints"]; !has {
		return overview
	}
	shapedSurface := copyMap(surface)
	delete(shapedSurface, "endpoints")
	shapedSurface["endpoints_shipped_at"] = "api_surface.endpoints"
	overview["api_surface"] = shapedSurface
	return overview
}

type serviceStoryBuildContext struct {
	workloadContext map[string]any
	apiSurface      map[string]any
	hasAPISurface   bool
}

type serviceStoryAPISurfaceCache struct {
	apiSurface    map[string]any
	hasAPISurface bool
}

const serviceStoryAPISurfaceCacheKey = "__service_story_normalized_api_surface"

func newServiceStoryBuildContext(workloadContext map[string]any) serviceStoryBuildContext {
	if cached, ok := workloadContext[serviceStoryAPISurfaceCacheKey].(serviceStoryAPISurfaceCache); ok {
		return serviceStoryBuildContext{
			workloadContext: workloadContext,
			apiSurface:      cached.apiSurface,
			hasAPISurface:   cached.hasAPISurface,
		}
	}
	apiSurface, ok := normalizedServiceAPISurface(workloadContext)
	return serviceStoryBuildContext{
		workloadContext: workloadContext,
		apiSurface:      apiSurface,
		hasAPISurface:   ok,
	}
}

func cacheServiceStoryBuildContext(buildCtx serviceStoryBuildContext) {
	if buildCtx.workloadContext == nil {
		return
	}
	if _, ok := buildCtx.workloadContext[serviceStoryAPISurfaceCacheKey]; ok {
		return
	}
	buildCtx.workloadContext[serviceStoryAPISurfaceCacheKey] = serviceStoryAPISurfaceCache{
		apiSurface:    buildCtx.apiSurface,
		hasAPISurface: buildCtx.hasAPISurface,
	}
}

func (c serviceStoryBuildContext) dossierAPISurface() map[string]any {
	if !c.hasAPISurface {
		return emptyServiceDossierAPISurface()
	}
	return c.apiSurface
}

// canonicalServiceName returns the workload context's canonical name. The
// implementation moved to querycontract for #6060; this wrapper keeps root
// callers unchanged.
func canonicalServiceName(requestedServiceName string, workloadContext map[string]any) string {
	return querycontract.CanonicalServiceName(requestedServiceName, workloadContext)
}

// distinctSortedInstanceField returns the sorted distinct values of key
// across instances. The implementation moved to querycontract for #6060;
// this wrapper keeps root callers unchanged.
func distinctSortedInstanceField(instances []map[string]any, key string) []string {
	return querycontract.DistinctSortedInstanceField(instances, key)
}

func BuildServiceDeploymentOverview(workloadContext map[string]any) map[string]any {
	return buildServiceDeploymentOverviewWithContext(newServiceStoryBuildContext(workloadContext))
}

func buildServiceDeploymentOverviewWithContext(buildCtx serviceStoryBuildContext) map[string]any {
	workloadContext := buildCtx.workloadContext
	instances, _ := workloadContext["instances"].([]map[string]any)
	platforms := distinctSortedInstanceField(instances, "platform_name")
	materializedEnvironments := distinctSortedInstanceField(instances, "environment")
	configEnvironments := querycontract.StringSliceVal(workloadContext, "observed_config_environments")

	hasLiveEvidence := storyHasLiveEvidence(workloadContext)
	hasDeploymentSources := storyHasDeploymentSources(workloadContext)
	tier := truth.ClassifyDeploymentTruthTier(
		hasLiveEvidence,
		len(instances) > 0,
		hasDeploymentSources,
		len(configEnvironments) > 0,
	)
	overview := map[string]any{
		"instance_count":                 len(instances),
		"environment_count":              len(materializedEnvironments),
		"materialized_environment_count": len(materializedEnvironments),
		"config_environment_count":       len(configEnvironments),
		"platform_count":                 len(platforms),
		"platforms":                      platforms,
		"environments":                   materializedEnvironments,
		"materialized_environments":      materializedEnvironments,
	}
	if tier != "" {
		overview["deployment_truth_tier"] = string(tier)
	}
	if len(configEnvironments) > 0 {
		overview["config_environments"] = configEnvironments
	}
	// The full hostnames and entrypoints arrays ship once, at the top level of
	// the context payload, where the response cap applies to them; the overview
	// carries only the counts (#7169).
	if hostnames := querycontract.MapSliceValue(workloadContext, "hostnames"); len(hostnames) > 0 {
		overview["hostname_count"] = len(hostnames)
	}
	if entrypoints := querycontract.MapSliceValue(workloadContext, "entrypoints"); len(entrypoints) > 0 {
		overview["entrypoint_count"] = len(entrypoints)
	}
	if networkPaths := querycontract.MapSliceValue(workloadContext, "network_paths"); len(networkPaths) > 0 {
		overview["network_path_count"] = len(networkPaths)
	}
	if buildCtx.hasAPISurface {
		overview["api_surface"] = buildCtx.apiSurface
	}
	if dependents := querycontract.MapSliceValue(workloadContext, "dependents"); len(dependents) > 0 {
		overview["dependent_count"] = len(dependents)
	}
	if consumers := querycontract.MapSliceValue(workloadContext, "consumer_repositories"); len(consumers) > 0 {
		overview["consumer_repository_count"] = len(consumers)
	}
	if provisioningChains := querycontract.MapSliceValue(workloadContext, "provisioning_source_chains"); len(provisioningChains) > 0 {
		overview["provisioning_source_chain_count"] = len(provisioningChains)
	}
	if cloudResources := querycontract.MapSliceValue(workloadContext, "cloud_resources"); len(cloudResources) > 0 {
		overview["cloud_resource_count"] = len(cloudResources)
		overview["cloud_relationship_basis"] = serviceCloudRelationshipBasis(cloudResources)
	}
	if cloudCandidates := querycontract.MapSliceValue(workloadContext, "uncorrelated_cloud_resources"); len(cloudCandidates) > 0 {
		overview["uncorrelated_cloud_resource_count"] = len(cloudCandidates)
		overview["missing_cloud_relationship"] = "workload_cloud_relationship"
	}
	if deploymentEvidence := querycontract.MapValue(workloadContext, "deployment_evidence"); len(deploymentEvidence) > 0 {
		if toolFamilies := serviceDeploymentToolFamilies(deploymentEvidence); len(toolFamilies) > 0 {
			overview["deployment_tool_families"] = toolFamilies
		}
		if artifactCount := querycontract.IntVal(deploymentEvidence, "artifact_count"); artifactCount > 0 {
			overview["deployment_evidence_artifact_count"] = artifactCount
		}
		if deliveryPaths := querycontract.MapSliceValue(deploymentEvidence, "delivery_paths"); len(deliveryPaths) > 0 {
			overview["delivery_path_count"] = len(deliveryPaths)
		}
		if deliveryWorkflows := querycontract.MapSliceValue(deploymentEvidence, "delivery_workflows"); len(deliveryWorkflows) > 0 {
			overview["delivery_workflow_count"] = len(deliveryWorkflows)
		}
		if sharedConfigPaths := querycontract.MapSliceValue(deploymentEvidence, "shared_config_paths"); len(sharedConfigPaths) > 0 {
			overview["shared_config_path_count"] = len(sharedConfigPaths)
		}
	}
	return overview
}

func serviceCloudRelationshipBasis(resources []map[string]any) string {
	if len(resources) == 0 {
		return ""
	}
	bases := map[string]struct{}{}
	for _, resource := range resources {
		basis := querycontract.StringVal(resource, "relationship_basis")
		if basis == "" {
			basis = "materialized_workload_cloud_relationship"
		}
		bases[basis] = struct{}{}
	}
	if len(bases) != 1 {
		return "mixed"
	}
	for basis := range bases {
		return basis
	}
	return ""
}

func buildServiceStorySectionsWithContext(buildCtx serviceStoryBuildContext) []map[string]any {
	workloadContext := buildCtx.workloadContext
	overview := buildServiceDeploymentOverviewWithContext(buildCtx)
	sections := []map[string]any{
		{
			"title": "deployment",
			"summary": fmt.Sprintf(
				"%d instance(s), %d environment signal(s), %d platform target(s)",
				querycontract.IntVal(overview, "instance_count"),
				querycontract.IntVal(overview, "environment_count"),
				querycontract.IntVal(overview, "platform_count"),
			),
		},
	}

	if hostnames := querycontract.MapSliceValue(workloadContext, "hostnames"); len(hostnames) > 0 {
		sections = append(sections, map[string]any{
			"title":   "entrypoints",
			"summary": fmt.Sprintf("%d observed hostname entrypoint(s)", len(hostnames)),
		})
	}
	if networkPaths := querycontract.MapSliceValue(workloadContext, "network_paths"); len(networkPaths) > 0 {
		sections = append(sections, map[string]any{
			"title":   "network",
			"summary": fmt.Sprintf("%d evidence-backed network path(s) connect entrypoints to runtime targets", len(networkPaths)),
		})
	}
	if buildCtx.hasAPISurface {
		sections = append(sections, map[string]any{
			"title": "api",
			"summary": fmt.Sprintf(
				"%d endpoint(s), %d method(s), %d spec file(s)",
				querycontract.IntVal(buildCtx.apiSurface, "endpoint_count"),
				querycontract.IntVal(buildCtx.apiSurface, "method_count"),
				querycontract.IntVal(buildCtx.apiSurface, "spec_count"),
			),
		})
	}
	if consumers := querycontract.MapSliceValue(workloadContext, "consumer_repositories"); len(consumers) > 0 {
		sections = append(sections, map[string]any{
			"title":   "consumers",
			"summary": fmt.Sprintf("%d consumer repo(s) observed from graph and content evidence", len(consumers)),
		})
	}
	if dependents := querycontract.MapSliceValue(workloadContext, "dependents"); len(dependents) > 0 {
		sections = append(sections, map[string]any{
			"title":   "dependents",
			"summary": fmt.Sprintf("%d graph-derived dependent repo(s) observed from typed relationships", len(dependents)),
		})
	}
	if provisioningChains := querycontract.MapSliceValue(workloadContext, "provisioning_source_chains"); len(provisioningChains) > 0 {
		sections = append(sections, map[string]any{
			"title":   "provisioning",
			"summary": fmt.Sprintf("%d provisioning source chain(s) observed", len(provisioningChains)),
		})
	}
	if deploymentEvidence := querycontract.MapValue(workloadContext, "deployment_evidence"); len(deploymentEvidence) > 0 {
		toolFamilies := serviceDeploymentToolFamilies(deploymentEvidence)
		deliveryPathCount := len(querycontract.MapSliceValue(deploymentEvidence, "delivery_paths"))
		if deliveryPathCount == 0 {
			deliveryPathCount = querycontract.IntVal(deploymentEvidence, "artifact_count")
		}
		sections = append(sections, map[string]any{
			"title": "delivery",
			"summary": fmt.Sprintf(
				"%d delivery evidence item(s) across tool families %s",
				deliveryPathCount,
				impact.JoinOrNone(toolFamilies),
			),
		})
	}
	if ciCDEvidence := querycontract.MapValue(workloadContext, "ci_cd_evidence"); len(ciCDEvidence) > 0 {
		sections = append(sections, map[string]any{
			"title":   "ci_cd",
			"summary": querycontract.CicdEvidenceStorySummary(ciCDEvidence),
		})
	}
	if section := deployedinfra.StorySection(querycontract.MapValue(workloadContext, "deployed_infrastructure")); section != nil {
		sections = append(sections, section)
	}
	if posture := querycontract.MapValue(workloadContext, "supply_chain_posture"); len(posture) > 0 {
		sections = append(sections, map[string]any{
			"title":   "supply_chain_posture",
			"summary": storySupplyChainPostureSummary(posture),
		})
	}
	return sections
}

func storyHasLiveEvidence(workloadContext map[string]any) bool {
	if querycontract.BoolVal(workloadContext, "_has_live_evidence") {
		return true
	}
	liveK8s := querycontract.MapValue(workloadContext, "live_kubernetes")
	if len(liveK8s) == 0 || querycontract.StringVal(liveK8s, "status") == "read_failed" {
		return false
	}
	targetWorkloadID := querycontract.SafeStr(workloadContext, "id")
	targetServiceName := querycontract.SafeStr(workloadContext, "name")
	if targetWorkloadID == "" && targetServiceName == "" {
		return false
	}
	matchesTarget := func(objWorkloadID, objName string) bool {
		if objWorkloadID != "" {
			return targetWorkloadID != "" && objWorkloadID == targetWorkloadID
		}
		return targetServiceName != "" && objName == targetServiceName
	}
	if rows, ok := liveK8s["objects"].([]kubernetes.ResourceRow); ok {
		for _, row := range rows {
			if matchesTarget(row.WorkloadID, row.Name) {
				return true
			}
		}
		return false
	}
	for _, obj := range querycontract.MapSliceValue(liveK8s, "objects") {
		if matchesTarget(querycontract.StringVal(obj, "workload_id"), querycontract.StringVal(obj, "name")) {
			return true
		}
	}
	return false
}

func storyHasDeploymentSources(workloadContext map[string]any) bool {
	if len(querycontract.MapSliceValue(workloadContext, "deployment_sources")) > 0 ||
		len(querycontract.MapSliceValue(workloadContext, "provisioning_source_chains")) > 0 {
		return true
	}
	if depEv := querycontract.MapValue(workloadContext, "deployment_evidence"); len(depEv) > 0 {
		if querycontract.IntVal(depEv, "artifact_count") > 0 ||
			len(querycontract.MapSliceValue(depEv, "artifacts")) > 0 ||
			len(querycontract.MapSliceValue(depEv, "delivery_paths")) > 0 ||
			len(querycontract.MapSliceValue(depEv, "delivery_workflows")) > 0 ||
			len(querycontract.MapSliceValue(depEv, "shared_config_paths")) > 0 {
			return true
		}
	}
	if cicdEv := querycontract.MapValue(workloadContext, "ci_cd_evidence"); len(cicdEv) > 0 {
		if len(querycontract.MapSliceValue(cicdEv, "deployments")) > 0 {
			return true
		}
	}
	return false
}

func storySupplyChainPostureSummary(posture map[string]any) string {
	dep := querycontract.MapValue(posture, "dependabot_alerts")
	code := querycontract.MapValue(posture, "code_scanning_alerts")
	secret := querycontract.MapValue(posture, "secret_scanning_alerts")
	cve := querycontract.MapValue(posture, "cve_impact")
	pkgs := querycontract.MapValue(posture, "package_dependencies")
	return fmt.Sprintf(
		"%d dependabot alert(s) (%d open), %d code scanning alert(s) (%d open), %d secret scanning alert(s) (%d open, metadata-only), %d CVE finding(s) (%d KEV, %d reachable), %d SBOM component(s)",
		querycontract.IntVal(dep, "total"), querycontract.IntVal(dep, "open"),
		querycontract.IntVal(code, "total"), querycontract.IntVal(code, "open"),
		querycontract.IntVal(secret, "total"), querycontract.IntVal(secret, "open"),
		querycontract.IntVal(cve, "total_findings"), querycontract.IntVal(cve, "kev_findings"), querycontract.IntVal(cve, "reachable_findings"),
		querycontract.IntVal(pkgs, "total_components"),
	)
}

func serviceDeploymentToolFamilies(deploymentEvidence map[string]any) []string {
	return querycontract.ServiceDeploymentToolFamilies(deploymentEvidence)
}

func buildServiceDocumentationOverview(
	ctx context.Context,
	graph querycontract.GraphQuery,
	workloadContext map[string]any,
	evidence QueryEvidence,
) map[string]any {
	repoID := querycontract.SafeStr(workloadContext, "repo_id")
	repoName := querycontract.SafeStr(workloadContext, "repo_name")
	if repoID == "" && repoName == "" {
		return nil
	}

	overview := map[string]any{
		"repo_id":               repoID,
		"repo_name":             repoName,
		"portable_identifier":   repoID,
		"docs_route_count":      len(evidence.DocsRoutes),
		"api_spec_count":        len(evidence.APISpecs),
		"entrypoint_host_count": len(buildServiceHostnameRows(evidence.Hostnames)),
	}

	if graph != nil && repoID != "" {
		row, err := graph.RunSingle(ctx, fmt.Sprintf(
			`MATCH (r:Repository {id: $repo_id}) RETURN %s`,
			repository.RepoProjection("r"),
		), map[string]any{"repo_id": repoID})
		if err == nil && row != nil {
			repo := repository.RepoRefFromRow(row)
			overview["remote_url"] = repo.RemoteURL
			overview["repo_slug"] = repo.RepoSlug
			overview["has_remote"] = repo.HasRemote
			overview["local_path_present"] = repo.LocalPath != ""
		}
	}

	specPaths := make([]string, 0, len(evidence.APISpecs))
	for _, spec := range evidence.APISpecs {
		specPaths = append(specPaths, spec.RelativePath)
	}
	sort.Strings(specPaths)
	if len(specPaths) > 0 {
		overview["api_spec_paths"] = specPaths
	}
	return overview
}

func buildServiceSupportOverview(workloadContext map[string]any) map[string]any {
	return buildServiceSupportOverviewWithContext(newServiceStoryBuildContext(workloadContext))
}

func buildServiceSupportOverviewWithContext(buildCtx serviceStoryBuildContext) map[string]any {
	workloadContext := buildCtx.workloadContext
	overview := map[string]any{
		"dependency_count":           len(querycontract.MapSliceValue(workloadContext, "dependencies")),
		"dependent_count":            len(querycontract.MapSliceValue(workloadContext, "dependents")),
		"consumer_repository_count":  len(querycontract.MapSliceValue(workloadContext, "consumer_repositories")),
		"provisioning_source_count":  len(querycontract.MapSliceValue(workloadContext, "provisioning_source_chains")),
		"observed_environment_count": len(querycontract.StringSliceVal(workloadContext, "observed_config_environments")),
		"entrypoint_host_count":      len(querycontract.MapSliceValue(workloadContext, "hostnames")),
		"entrypoint_count":           len(querycontract.MapSliceValue(workloadContext, "entrypoints")),
		"network_path_count":         len(querycontract.MapSliceValue(workloadContext, "network_paths")),
		"cloud_resource_count":       len(querycontract.MapSliceValue(workloadContext, "cloud_resources")),
		"has_api_surface":            len(querycontract.MapValue(workloadContext, "api_surface")) > 0,
		"has_documentation_overview": len(querycontract.MapValue(workloadContext, "documentation_overview")) > 0,
	}
	if buildCtx.hasAPISurface {
		overview["endpoint_count"] = querycontract.IntVal(buildCtx.apiSurface, "endpoint_count")
		overview["method_count"] = querycontract.IntVal(buildCtx.apiSurface, "method_count")
		overview["spec_count"] = querycontract.IntVal(buildCtx.apiSurface, "spec_count")
	}
	if deploymentEvidence := querycontract.MapValue(workloadContext, "deployment_evidence"); len(deploymentEvidence) > 0 {
		overview["deployment_tool_family_count"] = len(querycontract.StringSliceValue(deploymentEvidence, "tool_families"))
		overview["delivery_path_count"] = len(querycontract.MapSliceValue(deploymentEvidence, "delivery_paths"))
		overview["delivery_workflow_count"] = len(querycontract.MapSliceValue(deploymentEvidence, "delivery_workflows"))
	}
	if targetSupport := querycontract.MapValue(workloadContext, "target_support"); len(targetSupport) > 0 {
		overview["target_support"] = targetSupport
	}
	// #10656: the support overview ships on both the story and the service
	// context routes, so naming the paged consumer list here points both
	// surfaces at the full keyset-ordered set past the dossier read bound.
	// It names the tool only when a downstream read bound fired, because
	// only then is there a known remainder past the rendered rows.
	if downstreamBoundFired(workloadContext) {
		if serviceName := querycontract.SafeStr(workloadContext, "name"); serviceName != "" {
			overview["consumer_list_tool"] = "list_service_downstream_consumers"
			overview["consumer_list_path"] = "/api/v0/services/" + serviceName + "/downstream-consumers"
		}
	}
	return overview
}
