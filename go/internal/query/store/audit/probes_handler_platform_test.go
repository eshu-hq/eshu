// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// platformHandlerProbes drives the impact, compare, infra, catalog, dependency,
// ownership, evidence and content routes, each on a handler wired like
// production (probes_handler_wiring_test.go). A request names only the
// selectors the route needs to pass validation, so the recorded reads are the
// ones the handler issues for a first lookup. The routes that read further only
// after a hit (a found service or entity) or only for one request shape
// (changed paths) are driven again by the variants in
// probes_handler_hit_test.go.
func platformHandlerProbes() []handlerProbe {
	route := func(capability, variant, target, body string, build func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	const impactRoot = "/api/v0/impact/"
	return []handlerProbe{
		route("platform_impact.blast_radius", "repository target", impactRoot+"blast-radius", `{"target":"svc","target_type":"repository"}`, impactMount),
		route("platform_impact.change_surface", "by target", impactRoot+"change-surface", `{"target":"svc"}`, impactMount),
		route("platform_impact.change_surface", "investigate by service", impactRoot+"change-surface/investigate", `{"service_name":"svc"}`, impactMount),
		route("platform_impact.pre_change", "by service", impactRoot+"pre-change", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.developer_change_plan", "by service", impactRoot+"developer-change-plan", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.contract_impact", "by service", impactRoot+"contracts", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.entity_map", "map from", impactRoot+"entity-map", `{"from":"e","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.resource_investigation", "by query", impactRoot+"resource-investigation", `{"query":"q"}`, impactMount),
		route("platform_impact.resource_to_code", "from entity", impactRoot+"trace-resource-to-code", `{"start":"e"}`, impactMount),
		route("platform_impact.dependency_path", "source and target", impactRoot+"explain-dependency-path", `{"source":"a","target":"b"}`, impactMount),
		route("platform_impact.host_blast_radius", "by instance id", impactRoot+"host-blast-radius", `{"instance_id":"i-1234"}`, impactLocalAuthMount),
		route("security.toxic_combinations.list", "list findings", "/api/v0/security/toxic-combinations?limit=10", "", securityMount),
		route("security.findings.list", "list cloud security findings", "/api/v0/security/findings?limit=10", "", securityMount),
		route("security.findings.summary", "summarize cloud security findings", "/api/v0/security/findings/summary?group_by=account_id", "", securityMount),
		route("security.findings.coverage", "read AWS scan coverage matrix", "/api/v0/security/findings/coverage?limit=10", "", securityMount),
		route("security.cve.correlation", "correlate CVE end-to-end", "/api/v0/security/cve/CVE-2024-3094/correlation", "", securityMount),
		route("security.posture.summary", "composite security posture", "/api/v0/security/posture", "", securityMount),
		route("security.remediation.top_actions", "rank top remediation actions", "/api/v0/security/remediation/top-actions?limit=10", "", securityMount),
		route("security.remediation.resources", "per-resource remediation rollups", "/api/v0/security/remediation/resources?limit=10", "", securityMount),
		route("security.network.security_groups", "security groups posture", "/api/v0/security/network/security-groups?limit=10", "", securityMount),
		route("security.network.security_groups", "security group rules", "/api/v0/cloud/security-groups/rules?limit=10", "", securityMount),
		route("security.edge.cloudflare", "Cloudflare edge posture", "/api/v0/security/edge/cloudflare?limit=10", "", securityMount),
		route("security.compute_posture.list", "list compute posture", "/api/v0/security/compute-posture?limit=10", "", computePostureMount),
		route("security.compute_posture.summary", "summarize compute posture", "/api/v0/security/compute-posture/summary?group_by=env", "", computePostureMount),
		route("security.remediation.progress", "evaluate remediation progress", "/api/v0/security/remediation/progress?max_deltas=10", "", remediationProgressMount),
		route("security.trusted_advisor.checks.summary", "summarize trusted advisor checks", "/api/v0/security/trusted-advisor/checks/summary?group_by=status", "", trustedAdvisorMount),
		route("security.trusted_advisor.checks.list", "list trusted advisor checks", "/api/v0/security/trusted-advisor/checks?limit=10", "", trustedAdvisorMount),
		route("security.trusted_advisor.resources.list", "list trusted advisor resources", "/api/v0/security/trusted-advisor/resources?limit=10", "", trustedAdvisorMount),
		route("security.cloudtrail.activity.list", "list cloudtrail activity summaries", "/api/v0/security/cloudtrail/activity?limit=10", "", securityMount),
		route("code_to_cloud.trace_exposure_path", "by source", impactRoot+"trace-exposure-path", `{"source":"a","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.environment_compare", "two environments", "/api/v0/compare/environments", `{"workload_id":"w","left":"a","right":"b"}`, compareMount),
		route("platform_impact.context_overview", "ecosystem overview", "/api/v0/ecosystem/overview", "", infraMount),
		route("platform_impact.context_overview", "ecosystem dependency graph", "/api/v0/ecosystem/dependency-graph", "", infraMount),
		route("platform_impact.graph_summary_packet", "repository", "/api/v0/ecosystem/graph-summary", `{"repo_id":"repository:r"}`, infraMount),
		route("platform_impact.relationships_catalog", "catalog", "/api/v0/relationships/catalog", `{}`, infraMount),
		route("replatforming.posture", "default target", "/api/v0/replatforming/posture", "", iacPostureMount),
		route("replatforming.rogue_resources", "first page", "/api/v0/replatforming/rogue-resources?limit=10", "", iacPostureMount),
		route("platform_impact.infra_resource_aggregate", "count", "/api/v0/infra/resources/count", "", infraMount),
		route("platform_impact.catalog", "catalog list", "/api/v0/catalog", "", repositoryMount),
		route("platform_impact.catalog", "ecosystem overview", "/api/v0/ecosystem/overview", "", infraMount),
		route("platform_impact.container_image_list", "list", "/api/v0/images?limit=10", "", imageMount),
		route("dependencies.list", "by package", "/api/v0/dependencies?package=p&limit=10", "", dependencyMount),
		route("dependencies.list", "reverse by package", "/api/v0/dependencies?package=p&direction=reverse&limit=10", "", dependencyMount),
		route("dependencies.list", "every package", "/api/v0/dependencies?limit=10", "", dependencyMount),
		route("codeowners.ownership.list", "by repository", "/api/v0/codeowners/ownership?repository_id=repository:r&limit=10", "", codeownersMount),
		route("ownership.resource.resolve", "batch resolve", "/api/v0/ownership/resolve", `{"resources":["arn:aws:ecr:us-east-1:123456789012:repository/orders"]}`, ownershipMount),
		route("relationship_evidence.drilldown", "by resolved id", "/api/v0/evidence/relationships/abc", "", evidenceMount),
		route("code_search.content_search", "file search", "/api/v0/content/files/search", `{"pattern":"needle","repo_id":"repository:r"}`, contentMount),
		route("code_search.content_search", "dockerfile installs", "/api/v0/content/dockerfile-installs/search", `{"package":"curl","repo_id":"repository:r"}`, contentMount),
		route("symbol_graph.language_entities", "graph-backed function", "/api/v0/code/language-query", `{"language":"go","entity_type":"function","query":"handle","repo_id":"repository:r"}`, languageMount),
		route("symbol_graph.language_entities", "content-backed variable", "/api/v0/code/language-query", `{"language":"go","entity_type":"variable","query":"handle","repo_id":"repository:r"}`, languageMount),
	}
}

func impactMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredImpactHandler(sql, graph)
}

func impactLocalAuthMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredImpactHandlerProfile(sql, graph, querycontract.ProfileLocalAuthoritative)
}

func securityMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredSecurityHandler(sql, graph, querycontract.ProfileLocalAuthoritative)
}

func computePostureMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredComputePostureHandler(sql, graph, querycontract.ProfileLocalAuthoritative)
}

func remediationProgressMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredRemediationProgressHandler(sql, querycontract.ProfileLocalAuthoritative)
}

func trustedAdvisorMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredTrustedAdvisorHandler(sql, querycontract.ProfileLocalAuthoritative)
}

func compareMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredCompareHandler(sql, graph)
}

func infraMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredInfraHandler(sql, graph)
}

// iacPostureMount serves the graph-only replatforming posture routes on the
// production-wired IaC handler.
func iacPostureMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredIaCHandler(sql, graph)
}

func repositoryMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredRepositoryHandler(sql, graph)
}

func imageMount(_ *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredImageHandler(graph)
}

func dependencyMount(_ *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredDependencyHandler(graph)
}

func codeownersMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredCodeownersHandler(sql, graph)
}

func ownershipMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredOwnershipHandler(sql, graph)
}

func evidenceMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredEvidenceHandler(sql, graph)
}

func contentMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredContentHandler(sql)
}

func languageMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredLanguageHandler(sql, graph)
}
