// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// contextOverviewHandlerProbes drives every route the source credits to
// platform_impact.context_overview beyond the ecosystem overview probe in
// probes_handler_platform_test.go, each on a handler wired like production:
// the repository list, context, story, stats, coverage, tree, branches,
// deployed-infrastructure and working-context routes (wiredRepositoryHandler),
// the service and workload context, story, API surface, downstream consumer
// and investigation routes
// (wiredEntityHandler), the graph entity inventory, the registry bundle
// search (wiredCodeHandler), the ecosystem graph summary (wiredInfraHandler),
// and the service intelligence report with the winners read gate off and on
// (wiredReportHandler). The generic derivations in handlerProbes add the
// name-selector, graph-hit and scoped-grant variants, so a found repository,
// service or workload walks each route past its first lookup. The service and
// workload context and story lookups accept a row only when it is the
// workload the selector names (the id anchor check and the name-keyed
// candidate read), so those probes select hitRow's own workload by its id and
// its name; with any other selector the graph-hit variant answers not-found
// and the enrichment reads go unaudited. The repository context route runs a
// second time over the manifest delta overlay seed (manifestDeltaAnswer), so a
// found repository reads its manifest dependency section as deeply as the
// manifest route does.
func contextOverviewHandlerProbes() []handlerProbe {
	const capability = "platform_impact.context_overview"
	route := func(variant, target, body string, build func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	repositories := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredRepositoryHandler(sql, graph)
	}
	repositoriesDelta := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredRepositoryHandlerAnswering(sql, graph, manifestDeltaAnswer("superseded"))
	}
	entities := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredEntityHandler(sql, graph)
	}
	inventory := func(_ *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredGraphEntityInventoryHandler(graph)
	}
	code := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter { return wiredCodeHandler(sql, graph, "") }
	report := func(winners bool) func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			reportSectionsReady(sql)
			return wiredReportHandler(sql, graph, winners)
		}
	}
	const repo = "/api/v0/repositories/" + canonicalProbeRepo
	const svc = "/api/v0/services/svc"
	hit := hitRow()
	foundService := "/api/v0/services/" + hit["name"].(string)
	foundWorkload := "/api/v0/workloads/" + hit["id"].(string)
	return []handlerProbe{
		route("repository list", "/api/v0/repositories?limit=10", "", repositories),
		route("repository context", repo+"/context", "", repositories),
		route("repository context, full evidence", repo+"/context?evidence_detail=full", "", repositories),
		route(repositoryContextDeltaVariant, repo+"/context", "", repositoriesDelta),
		route("repository story", repo+"/story", "", repositories),
		route("repository story, full evidence", repo+"/story?evidence_detail=full", "", repositories),
		route("repository stats", repo+"/stats", "", repositories),
		route("repository coverage", repo+"/coverage", "", repositories),
		route("repository tree", repo+"/tree", "", repositories),
		route("repository branches", repo+"/branches", "", repositories),
		route("repository deployed infrastructure", repo+"/deployed-infrastructure?limit=10", "", repositories),
		route("repository working context", repo+"/working-context", "", repositories),
		route("repository working context, environment", repo+"/working-context?environment=prod", "", repositories),
		route("service context", foundService+"/context", "", entities),
		route("service context, environment", foundService+"/context?environment=prod&evidence_detail=full", "", entities),
		route("service story", svc+"/story?repo="+canonicalProbeRepo, "", entities),
		route("service api surface", svc+"/api-surface/endpoints?limit=10", "", entities),
		route("service downstream consumers", svc+"/downstream-consumers?limit=10", "", entities),
		route("service investigation", "/api/v0/investigations/services/svc?question=why", "", entities),
		route("workload context", foundWorkload+"/context", "", entities),
		route("workload story", foundWorkload+"/story", "", entities),
		route("graph entity inventory", "/api/v0/graph/entities?limit=10", "", inventory),
		route("graph entity inventory, kind and search", "/api/v0/graph/entities?kind=repositories&q=e&limit=10", "", inventory),
		route("registry bundle search", "/api/v0/code/bundles", `{"query":"left-pad","limit":5}`, code),
		route("ecosystem graph summary", "/api/v0/ecosystem/graph-summary", `{"repo_id":"repository:r"}`, infraMount),
		route("service intelligence report"+winnersGateSuffix(false), svc+"/intelligence-report", "", report(false)),
		route("service intelligence report"+winnersGateSuffix(true), svc+"/intelligence-report", "", report(true)),
	}
}

// repositoryContextDeltaVariant is the repository context probe over the
// manifest delta overlay seed.
const repositoryContextDeltaVariant = "repository context, manifest delta overlay"

// reportSectionsReady answers the statements that gate the report's two
// section sources, so the report probe reads as deep as each section does in
// production: the catalog service id resolver answers one id (the incident
// evidence load follows), and the supply chain readiness and winners watermark
// reads answer as explainReady does (the aggregate read follows).
func reportSectionsReady(recorder *audit.Recorder) {
	explainReady(recorder)
	supply := recorder.Rows
	recorder.Rows = func(sql string) db.Rows {
		if strings.Contains(sql, "AS service_id") && strings.Contains(sql, "reducer_service_catalog_correlation") {
			return audit.StaticRows([]any{"catalog-service:svc"})
		}
		return supply(sql)
	}
}
