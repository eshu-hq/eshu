// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// routeHandlerProbes drives the routes and request shapes a capability serves
// beyond its first probed route: every route the source attributes to the
// capability (TestHandlerProbesCoverEveryCapabilityRoute) and the request
// shapes of an already-probed route that take another read path (an unscoped
// caller, another target type, another inventory kind). Each request carries
// only the selectors its route validates, so a handler that answers 400 before
// any read never stands in for a probe (TestHandlerProbedCapabilitiesReadOnlyDeclaredStores
// fails a probe that issues no read).
func routeHandlerProbes() []handlerProbe {
	route := func(capability, variant, target, body string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	code := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter { return wiredCodeHandler(sql, graph, "") }
	// The divergence routes are unsupported in production; the probe uses the
	// first profile that serves them, as the findings probe does.
	codeLocal := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredCodeHandler(sql, graph, querycontract.ProfileLocalAuthoritative)
	}
	deployConfigMount := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredDeployConfigHandler(sql, graph)
	}
	const codeRoot = "/api/v0/code/"
	const contentRoot = "/api/v0/content/"
	const impactRoot = "/api/v0/impact/"
	return []handlerProbe{
		route("code_divergence.findings", "investigate", codeRoot+"divergence/investigate", `{"repo_id":"repository:r","kind":"exact","fingerprint":"f"}`, codeLocal),
		route("code_divergence.findings", "report", codeRoot+"divergence/report", `{"repo_id":"repository:r","top_per_kind":5}`, codeLocal),
		route("code_quality.dead_code", "cross repo with consumers", codeRoot+"dead-code/cross-repo", `{"repo_id":"repository:r","consumer_repo_ids":["repository:s"],"limit":5}`, code),
		route("code_quality.dead_code", "cross repo", codeRoot+"dead-code/cross-repo", `{"repo_id":"repository:r","limit":5}`, code),
		route("code_quality.dead_code", "investigate", codeRoot+"dead-code/investigate", `{"repo_id":"repository:r","limit":5}`, code),
		route("code_quality.dead_code", "every granted repository", codeRoot+"dead-code", `{"limit":5}`, code),
		route("code_quality.complexity", "most complex, unscoped", codeRoot+"complexity", `{"limit":5}`, code),
		route("code_quality.refactoring", "complexity check", codeRoot+"quality/inspect", `{"repo_id":"repository:r","check":"complexity","limit":5}`, code),
		route("code_inventory.structural", "function count by file", codeRoot+"structure/inventory", `{"repo_id":"repository:r","inventory_kind":"function_count_by_file","limit":5}`, code),
		route("code_inventory.structural", "dataclass", codeRoot+"structure/inventory", `{"repo_id":"repository:r","inventory_kind":"dataclass","limit":5}`, code),
		route("code_inventory.structural", "super call", codeRoot+"structure/inventory", `{"repo_id":"repository:r","inventory_kind":"super_call","limit":5}`, code),
		route("call_graph.call_chain_path", "entity ids", codeRoot+"call-chain", `{"start_entity_id":"e1","end_entity_id":"e2"}`, code),
		route("symbol_graph.import_dependencies", "importers", codeRoot+"imports/investigate", `{"query_type":"importers","repo_id":"repository:r","target_module":"m","limit":5}`, code),
		route("code_search.content_search", "repository file content", "/api/v0/repositories/repository:r/content?path=a.go", "", repositoryMount),
		route("code_search.content_search", "file read", contentRoot+"files/read", `{"repo_id":"repository:r","relative_path":"a.go"}`, contentMount),
		route("code_search.content_search", "file lines", contentRoot+"files/lines", `{"repo_id":"repository:r","relative_path":"a.go","start_line":1,"end_line":2}`, contentMount),
		route("code_search.content_search", "entity read", contentRoot+"entities/read", `{"entity_id":"e1"}`, contentMount),
		route("code_search.content_search", "entity search", contentRoot+"entities/search", `{"query":"needle","repo_id":"repository:r"}`, contentMount),
		route("code_search.content_search", "entity search, unscoped", contentRoot+"entities/search", `{"query":"needle"}`, contentMount),
		route("code_search.content_search", "file search, unscoped", contentRoot+"files/search", `{"pattern":"needle"}`, contentMount),
		route("code_search.content_search", "php directive", contentRoot+"php-config/search", `{"directive":"memory_limit","repo_id":"repository:r"}`, contentMount),
		route("code_search.content_search", "php server mode", contentRoot+"php-config/search", `{"mode":"php-fpm"}`, contentMount),
		route("code_search.content_search", "deployment config, service filter", "/api/v0/deployment-config/query", `{"service_name":"svc","limit":10}`, deployConfigMount),
		route("code_search.content_search", "deployment config, unscoped", "/api/v0/deployment-config/query", `{"config_kind":"datasource","limit":10}`, deployConfigMount),
		route("platform_impact.catalog", "repositories by language", "/api/v0/repositories/by-language?language=go&limit=10", "", repositoryMount),
		route("platform_impact.catalog", "repositories by language count", "/api/v0/repositories/by-language/count?language=go", "", repositoryMount),
		route("platform_impact.catalog", "language inventory", "/api/v0/repositories/language-inventory?limit=10", "", repositoryMount),
		route("platform_impact.relationships_catalog", "edges for one verb", "/api/v0/relationships/edges", `{"verb":"CALLS","limit":5}`, infraMount),
		route("platform_impact.blast_radius", "terraform module target", impactRoot+"blast-radius", `{"target":"m","target_type":"terraform_module"}`, impactMount),
		route("platform_impact.blast_radius", "crossplane xrd target", impactRoot+"blast-radius", `{"target":"m","target_type":"crossplane_xrd"}`, impactMount),
		route("platform_impact.blast_radius", "sql table target", impactRoot+"blast-radius", `{"target":"m","target_type":"sql_table"}`, impactMount),
		route("platform_impact.blast_radius", "repository target, unscoped", impactRoot+"blast-radius", `{"target":"svc","target_type":"repository"}`, impactMount),
		route("platform_impact.infra_resource_aggregate", "count by provider", "/api/v0/infra/resources/count?provider=aws", "", infraMount),
	}
}
