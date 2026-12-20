// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// factHandlerProbes drives the documentation, semantic evidence, cloud
// inventory and cloud resource list routes on handlers wired like production
// (probes_handler_wiring_l4_test.go), then the freshness changed-since
// probes (probes_handler_l4_freshness_test.go).
func factHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, "")
		}}
	}
	const facts = "/api/v0/documentation/facts?limit=10&"
	const search = "/api/v0/documentation/search?limit=10&"
	const findings = "/api/v0/documentation/findings?limit=10&"
	const hints = "/api/v0/semantic/code-hints?limit=10&"
	const observations = "/api/v0/semantic/documentation-observations?limit=10&"
	return append([]handlerProbe{
		get("documentation_facts.list", "by scope", facts+"scope_id=scope:a", documentationMount),
		get("documentation_facts.list", "explicit generation", facts+"scope_id=scope:a&generation_id=gen:a", documentationMount),
		get("documentation_facts.list", "by repository target", facts+"repo=repository:r", documentationMount),
		get("documentation_facts.list", "by service target", facts+"service_id=svc", documentationMount),
		get("documentation_facts.list", "by document, text query, later page", facts+"document_id=doc:a&q=needle&cursor=25", documentationMount),
		get("documentation_facts.list", "every source, no anchor", facts+"fact_kind=source", documentationMount),
		get("documentation_facts.list", "semantic observation kind", facts+"scope_id=scope:a&fact_kind=semantic_observation", documentationMount),
		get("documentation.search", "by query and class", search+"q=runbook&source_system=confluence&space_key=OPS&document_class=runbook", documentationMount),
		get("documentation.search", "by scope", search+"scope_id=scope:a", documentationMount),
		get("documentation_findings.list", "by scope", findings+"scope_id=scope:a", documentationMount),
		get("documentation_findings.list", "explicit generation", findings+"scope_id=scope:a&generation_id=gen:a", documentationMount),
		get("documentation_findings.list", "by repository target", findings+"repo=repository:r", documentationMount),
		get("documentation_findings.list", "by entity target", findings+"target_kind=entity&target_id=e", documentationMount),
		get("documentation_findings.list", "by service target", findings+"service_id=svc", documentationMount),
		get("documentation_findings.list", "every finding, later page", findings+"cursor=25", documentationMount),
		get("semantic_evidence.code_hints.list", "by repository", hints+"repo=repository:r", semanticEvidenceMount),
		get("semantic_evidence.code_hints.list", "explicit generation", hints+"scope_id=scope:a&generation_id=gen:a", semanticEvidenceMount),
		get("semantic_evidence.code_hints.list", "by path, text query, later page", hints+"relative_path=a.go&q=needle&cursor=25", semanticEvidenceMount),
		get("semantic_evidence.documentation_observations.list", "by repository", observations+"repo=repository:r", semanticEvidenceMount),
		get("semantic_evidence.documentation_observations.list", "explicit generation", observations+"scope_id=scope:a&generation_id=gen:a", semanticEvidenceMount),
		get("semantic_evidence.documentation_observations.list", "by document, text query, later page", observations+"document_id=doc:a&q=needle&cursor=25", semanticEvidenceMount),
		get("cloud_inventory.readback.list", "by scope", "/api/v0/cloud/inventory?scope_id=scope:a&limit=10", cloudInventoryMount),
		get("cloud_inventory.readback.list", "every scope, later page", "/api/v0/cloud/inventory?limit=10&cursor=25", cloudInventoryMount),
		get("cloud_inventory.readback.list", "account alias, provider and origin", "/api/v0/cloud/inventory?provider=aws&account_id=123&management_origin=observed&limit=10", cloudInventoryMount),
		get("cloud_dns.records.list", "unfiltered page", "/api/v0/cloud/dns-records?limit=10", cloudDNSMount),
		get("cloud_dns.records.list", "every filter", "/api/v0/cloud/dns-records?provider=aws&account_id=111122223333&hosted_zone_id=Z1&hosted_zone_name=example.com&record_name=app.example.com&record_type=A&target=alb&owning_repo_id=repo-1&limit=10", cloudDNSMount),
		get("terraform_catalog.providers.list", "unfiltered page", "/api/v0/terraform/providers?limit=10", terraformCatalogMount),
		get("terraform_catalog.providers.list", "every filter and version comparison", "/api/v0/terraform/providers?provider_source=hashicorp/aws&repo_id=repository:r&source_kind=lockfile&version_below=5.10.0&limit=10", terraformCatalogMount),
		get("terraform_catalog.providers.list", "grouped by provider_source", "/api/v0/terraform/providers?group_by=provider_source&major_below=5&limit=10", terraformCatalogMount),
		get("terraform_catalog.providers.list", "grouped by version", "/api/v0/terraform/providers?group_by=version&limit=10", terraformCatalogMount),
		get("terraform_catalog.providers.list", "grouped by repo", "/api/v0/terraform/providers?group_by=repo&limit=10", terraformCatalogMount),
		get("terraform_catalog.modules.list", "unfiltered page", "/api/v0/terraform/modules?limit=10", terraformCatalogMount),
		get("terraform_catalog.modules.list", "every filter and version comparison", "/api/v0/terraform/modules?source=terraform-aws-modules/vpc/aws&source_kind=registry&repo_id=repository:r&version_below=5.10.0&limit=10", terraformCatalogMount),
		get("terraform_catalog.modules.list", "grouped by source", "/api/v0/terraform/modules?group_by=source&version_below=5.0&limit=10", terraformCatalogMount),
		get("terraform_catalog.modules.list", "grouped by source_version", "/api/v0/terraform/modules?group_by=source_version&limit=10", terraformCatalogMount),
		get("terraform_catalog.modules.list", "grouped by repo", "/api/v0/terraform/modules?group_by=repo&limit=10", terraformCatalogMount),
	}, slices.Concat(cloudResourceListHandlerProbes(), freshnessHandlerProbes(), changedSinceHandlerProbes())...)
}

// cloudResourceListHandlerProbes drives GET /api/v0/cloud/resources, the
// platform_impact.cloud_resource_list route on the InfraHandler, unfiltered,
// with every filter, and on a keyset page. Its statement's source-fact
// liveness check restricts no kind; the kindFreeReads pin in kind_free.go
// attributes it to both fact_records tokens
// (TestCloudResourceListPinAttributesEveryKind).
func cloudResourceListHandlerProbes() []handlerProbe {
	get := func(variant, target string) handlerProbe {
		return handlerProbe{"platform_impact.cloud_resource_list", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredInfraHandler(sql, graph), target, "")
		}}
	}
	return []handlerProbe{
		get("every resource", "/api/v0/cloud/resources?limit=10"),
		get("every filter", "/api/v0/cloud/resources?limit=10&provider=aws&resource_type=aws_s3_bucket&region=us-east-1&account_id=123"),
		get("extended filters", "/api/v0/cloud/resources?limit=10&management_origin=declared&owning_repo_id=repository:r"),
		get("keyset page", "/api/v0/cloud/resources?limit=10&after_resource_type=aws_s3_bucket&after_id=arn:a"),
		get("summary by resource_type", "/api/v0/cloud/resources/summary?group_by=resource_type&provider=aws"),
		get("summary by provider", "/api/v0/cloud/resources/summary?group_by=provider"),
		get("summary by service_kind", "/api/v0/cloud/resources/summary?group_by=service_kind&include_catalog=true&provider=aws"),
		get("summary by management_origin", "/api/v0/cloud/resources/summary?group_by=management_origin&provider=aws"),
		get("summary by owning_repo_id", "/api/v0/cloud/resources/summary?group_by=resource_type&owning_repo_id=repository:r"),
		get("resource types catalog", "/api/v0/cloud/resource-types?limit=10"),
		get("resource types filtered", "/api/v0/cloud/resource-types?limit=10&provider=aws&service_kind=s3"),
	}
}

func documentationMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredDocumentationHandler(sql)
}

func semanticEvidenceMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredSemanticEvidenceHandler(sql)
}

func cloudInventoryMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredCloudInventoryHandler(sql)
}

func cloudDNSMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredCloudDNSHandler(sql)
}

func terraformCatalogMount(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
	return wiredTerraformCatalogHandler(sql)
}
