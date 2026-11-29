// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/compare"
	"github.com/eshu-hq/eshu/go/internal/query/dependency"
	"github.com/eshu-hq/eshu/go/internal/query/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/impact"
	"github.com/eshu-hq/eshu/go/internal/query/language"
	"github.com/eshu-hq/eshu/go/internal/query/repository"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// platformHandlerProbes drives the impact, compare, infra, catalog, dependency,
// ownership, evidence and content routes. A request names only the selectors the
// route needs to pass validation, so the recorded reads are the ones the handler
// issues for a first lookup. The routes that read further only after a hit (a
// found service or entity) or only for one request shape (changed paths) are
// driven again by the variants in probes_handler_hit_test.go.
func platformHandlerProbes() []handlerProbe {
	route := func(capability, variant, target, body string, mount func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux)) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) {
			serve(ctx, mount(sql, graph), target, body)
		}}
	}
	infraMount := func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
		return (&query.InfraHandler{Neo4j: graph}).Mount
	}
	const impactRoot = "/api/v0/impact/"
	return []handlerProbe{
		route("platform_impact.blast_radius", "repository target", impactRoot+"blast-radius", `{"target":"svc","target_type":"repository","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.change_surface", "by target", impactRoot+"change-surface", `{"target":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.change_surface", "investigate by service", impactRoot+"change-surface/investigate", `{"service_name":"svc"}`, impactMount),
		route("platform_impact.pre_change", "by service", impactRoot+"pre-change", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.developer_change_plan", "by service", impactRoot+"developer-change-plan", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.contract_impact", "by service", impactRoot+"contracts", `{"service_name":"svc","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.entity_map", "map from", impactRoot+"entity-map", `{"from":"e","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.resource_investigation", "by query", impactRoot+"resource-investigation", `{"query":"q","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.resource_to_code", "from entity", impactRoot+"trace-resource-to-code", `{"start":"e","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.dependency_path", "source and target", impactRoot+"explain-dependency-path", `{"source":"a","target":"b"}`, impactMount),
		route("code_to_cloud.trace_exposure_path", "by source", impactRoot+"trace-exposure-path", `{"source":"a","repo_id":"repository:r"}`, impactMount),
		route("platform_impact.environment_compare", "two environments", "/api/v0/compare/environments", `{"workload_id":"w","left":"a","right":"b"}`, compareMount),
		route("platform_impact.context_overview", "ecosystem overview", "/api/v0/ecosystem/overview", "", infraMount),
		route("platform_impact.graph_summary_packet", "repository", "/api/v0/ecosystem/graph-summary", `{"repo_id":"repository:r"}`, infraMount),
		route("platform_impact.relationships_catalog", "catalog", "/api/v0/relationships/catalog", `{}`, infraMount),
		route("platform_impact.infra_resource_aggregate", "count", "/api/v0/infra/resources/count", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&query.InfraHandler{Neo4j: graph, Aggregates: query.NewInfraResourceAggregateStoreWithReadStore(graph, sql, nil)}).Mount
			}),
		route("platform_impact.catalog", "catalog list", "/api/v0/catalog", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&repository.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(sql)}).Mount
			}),
		route("platform_impact.container_image_list", "list", "/api/v0/images?limit=10", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&query.ImageHandler{Neo4j: graph}).Mount
			}),
		route("dependencies.list", "by package", "/api/v0/dependencies?package_id=p&limit=10", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&dependency.Handler{Neo4j: graph}).Mount
			}),
		route("codeowners.ownership.list", "by repository", "/api/v0/codeowners/ownership?repository_id=repository:r&limit=10", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&codeowners.Handler{Neo4j: graph, Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(sql)}).Mount
			}),
		route("relationship_evidence.drilldown", "by resolved id", "/api/v0/evidence/relationships/abc", "",
			func(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
				return (&evidence.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(sql)}).Mount
			}),
		route("code_search.content_search", "file search", "/api/v0/content/files/search", `{"pattern":"needle","repo_id":"repository:r"}`, contentMount),
		route("code_search.content_search", "dockerfile installs", "/api/v0/content/dockerfile-installs/search", `{"package":"curl","repo_id":"repository:r"}`, contentMount),
		route("symbol_graph.language_entities", "graph-backed function", "/api/v0/code/language-query", `{"language":"go","entity_type":"function","query":"handle","repo_id":"repository:r"}`, languageMount),
		route("symbol_graph.language_entities", "content-backed variable", "/api/v0/code/language-query", `{"language":"go","entity_type":"variable","query":"handle","repo_id":"repository:r"}`, languageMount),
	}
}

func impactMount(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
	return (&impact.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(sql)}).Mount
}

func compareMount(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
	return (&compare.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(sql)}).Mount
}

func contentMount(sql *audit.Recorder, _ *audit.GraphRecorder) func(*http.ServeMux) {
	return (&query.ContentHandler{Content: query.NewContentReaderWithReadStore(sql)}).Mount
}

func languageMount(sql *audit.Recorder, graph *audit.GraphRecorder) func(*http.ServeMux) {
	return (&language.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(sql)}).Mount
}
