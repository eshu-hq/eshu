// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// probeImageRepository is an OCI registry repository id; the tag history
// route answers 400 before any read for an id without the oci-registry://
// prefix or a request without a tag.
const probeImageRepository = "oci-registry://registry.example/team/app"

// graphHandlerProbes drives the graph-anchored routes of the container image
// tag history, runtime declaration, SSM host inventory, deployment chain and
// deployment config influence capabilities on handlers wired like production
// (probes_handler_wiring_graph_test.go, wiredImpactHandler and
// wiredInfraHandler). Each route's request variants select its read branches:
// a first page and a later offset page for tag history, a plain list, a
// filtered list and a version comparison (the exclusion count) for runtime
// declarations, the instance, account and region, status and later-page
// requests for SSM hosts, the free-text, typed, kind, category, provider and
// environment searches for infra resources, and an unfiltered and a typed
// relationship read. The
// generic graph-hit variants (graphHitProbes) supply the found rows behind the
// repository name and workload reads, and foundServiceProbes
// (probes_handler_graph_seeded_test.go) walks a found service into its
// content and relationship reads, and on the trace route its ECS task and
// live pod template reads.
func graphHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, "")
		}}
	}
	post := func(capability, variant, target, body string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	tagHistory := func(_ *audit.Recorder, graph *audit.GraphRecorder) mounter { return wiredTagHistoryHandler(graph) }
	ssmHosts := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredSSMHostInventoryHandler(sql, graph)
	}
	declarations := func(_ *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredRuntimeDeclarationHandler(graph)
	}

	const (
		tagRoute        = "/api/v0/images/tag-history?repository_id=" + probeImageRepository + "&tag=latest&limit=10"
		declRoute       = "/api/v0/runtime-declarations/query"
		ssmRoute        = "/api/v0/cloud/ssm-host-inventory?limit=10"
		ssmSummaryRoute = "/api/v0/cloud/ssm-host-inventory/summary?group_by=platform_name&limit=10"
		traceRoute      = "/api/v0/impact/trace-deployment-chain"
		configRoute     = "/api/v0/impact/deployment-config-influence"
		searchRoute     = "/api/v0/infra/resources/search"
		relRoute        = "/api/v0/infra/relationships"
		tagCap          = "platform_impact.container_image_tag_history"
		declCap         = "runtime_declaration.version.list"
		ssmCap          = "ssm_host_inventory.readback.list"
		ssmSummaryCap   = "ssm_host_inventory.readback.summary"
		chainCap        = "platform_impact.deployment_chain"
		configCap       = "platform_impact.deployment_config_influence"
	)
	return append(append(foundServiceProbes(), deltaUnionCompletenessProbe()),
		get(tagCap, "first page", tagRoute, tagHistory),
		get(tagCap, "later offset page", tagRoute+"&offset=25", tagHistory),

		post(declCap, "list", declRoute, `{"limit":10}`, declarations),
		post(declCap, "runtime, source kind and repository filter", declRoute,
			`{"runtime":"go","source_kind":"go_mod","repo_ids":["`+canonicalProbeRepo+`"],"limit":10}`, declarations),
		post(declCap, "major version comparison", declRoute, `{"runtime":"go","major_below":2,"limit":10}`, declarations),
		post(declCap, "version comparison", declRoute, `{"runtime":"go","version_below":"1.22","limit":10}`, declarations),

		get(ssmCap, "unfiltered page", ssmRoute, ssmHosts),
		get(ssmCap, "instance", ssmRoute+"&instance_id=i-1", ssmHosts),
		get(ssmCap, "account and region", ssmRoute+"&account_id="+probeAccount+"&region=us-east-1", ssmHosts),
		get(ssmCap, "status", ssmRoute+"&status=stale", ssmHosts),
		get(ssmCap, "later page", ssmRoute+"&cursor=10", ssmHosts),
		get(ssmSummaryCap, "grouped summary", ssmSummaryRoute, ssmHosts),

		post(chainCap, "trace deployment chain", traceRoute, `{"service_name":"handle"}`, impactMount),
		post(chainCap, "trace deployment chain, related module usage", traceRoute,
			`{"service_name":"handle","include_related_module_usage":true,"max_depth":4}`, impactMount),
		post(chainCap, "trace deployment chain, direct only", traceRoute, `{"service_name":"handle","direct_only":true}`, impactMount),
		post(chainCap, "infra search, free text", searchRoute, `{"query":"bucket","limit":10}`, infraMount),
		post(chainCap, "infra search, typed resource", searchRoute, `{"query":"aws::s3::bucket","limit":10}`, infraMount),
		post(chainCap, "infra search, kind", searchRoute, `{"kind":"aws_s3_bucket","limit":10}`, infraMount),
		post(chainCap, "infra search, category", searchRoute, `{"category":"k8s","limit":10}`, infraMount),
		post(chainCap, "infra search, provider", searchRoute, `{"provider":"aws","limit":10}`, infraMount),
		post(chainCap, "infra search, environment", searchRoute, `{"environment":"prod","limit":10}`, infraMount),
		post(chainCap, "infra relationships", relRoute, `{"entity_id":"e1"}`, infraMount),
		post(chainCap, "infra relationships, typed", relRoute, `{"entity_id":"e1","relationship_type":"DEPLOYS_FROM"}`, infraMount),

		get("platform_impact.cloud_resource_list", "cloud resource relationships", "/api/v0/cloud/resources/aws:123:us-east-1:aws_ec2_security_group:sg-1/relationships", infraMount),
		get("platform_impact.cloud_resource_list", "cloud resource relationships filtered", "/api/v0/cloud/resources/aws:123:us-east-1:aws_ec2_security_group:sg-1/relationships?direction=outbound&relationship_type=ALLOWS_INGRESS&target_type=SecurityGroupRule&account_id=123&limit=10", infraMount),
		post(configCap, "service", configRoute, `{"service_name":"handle","limit":10}`, impactMount),
		post(configCap, "workload and environment", configRoute,
			`{"workload_id":"e1","environment":"prod","limit":10}`, impactMount),
	)
}
