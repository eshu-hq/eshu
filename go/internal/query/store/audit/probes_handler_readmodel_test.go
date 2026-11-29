// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// readModelHandlerProbes drives the routes whose store-level probes in
// probes_pg3_test.go call one store method directly: the IaC inventory and
// dead-IaC routes, the service catalog correlation list, and semantic search.
// Each runs on a handler wired like production, so the reads its other ports
// add (readiness checks, scope resolution, the vector-ready watermark) are
// recorded too.
//
// An unscoped caller has AllScopes, so the IaC inventory store first asks
// whether the infra read model is ready; the "read model ready" variants
// answer that check true so the search and summary statements of the table
// path are issued as well. Semantic search returns an empty page unless the
// repository resolves to an active scope, so its variants answer the scope
// lookup with one scope id.
func readModelHandlerProbes() []handlerProbe {
	iacRoute := func(variant, target string, ready bool) handlerProbe {
		return handlerProbe{"iac_inventory.resources.list", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			if ready {
				sql.Rows = answer("infra_resource_entity_backfill_markers", true)
			}
			return serve(ctx, wiredIaCHandler(sql, graph), target, "")
		}}
	}
	semantic := func(mode string) handlerProbe {
		return handlerProbe{"semantic_search.curated_retrieval", mode + " mode, scope found", func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			sql.Rows = answer("SELECT scope_id\nFROM ingestion_scopes", "scope:a")
			return serve(ctx, wiredSemanticSearchHandler(sql), "/api/v0/search/semantic",
				`{"repo_id":"repository:r","query":"q","mode":"`+mode+`","limit":10,"timeout_ms":1000}`)
		}}
	}
	const resources = "/api/v0/iac/resources?kind=resource&q=q&limit=10"
	return []handlerProbe{
		iacRoute("search, read model not ready", resources, false),
		iacRoute("search, read model ready", resources, true),
		iacRoute("search with facets, read model ready", resources+"&include_facets=true", true),
		{"iac_quality.dead_iac", "repository", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredIaCHandler(sql, graph), "/api/v0/iac/dead", `{"repo_id":"repository:r","limit":10}`)
		}},
		{"service_catalog.correlations.list", "by repository", func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			return serve(ctx, wiredServiceCatalogHandler(sql), "/api/v0/service-catalog/correlations?repository_id=repository:r&limit=10", "")
		}},
		{"service_catalog.correlations.list", "by scope", func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			return serve(ctx, wiredServiceCatalogHandler(sql), "/api/v0/service-catalog/correlations?scope_id=scope:a&limit=10", "")
		}},
		semantic("hybrid"),
		semantic("semantic"),
		semantic("keyword"),
		{"platform_impact.infra_resource_aggregate", "count, read model ready", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			sql.Rows = answer("infra_resource_entity_backfill_markers", true)
			return serve(ctx, wiredInfraHandler(sql, graph), "/api/v0/infra/resources/count", "")
		}},
		{"platform_impact.infra_resource_aggregate", "inventory, read model ready", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			sql.Rows = answer("infra_resource_entity_backfill_markers", true)
			return serve(ctx, wiredInfraHandler(sql, graph), "/api/v0/infra/resources/inventory?group_by=provider&limit=10", "")
		}},
	}
}

// answer returns a Recorder.Rows hook that answers every statement containing
// marker with one row holding value, and every other statement with no rows.
func answer(marker string, value any) func(string) db.Rows {
	return func(sql string) db.Rows {
		if strings.Contains(sql, marker) {
			return audit.StaticRows([]any{value})
		}
		return nil
	}
}
