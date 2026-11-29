// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/semanticsearch"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/searchretrieval"
)

// pgProbes3 drives the store-level probes of the third batch (#11212): the
// service catalog correlation read, the IaC inventory and reachability reads,
// and the semantic search index. Each store call here is also driven through
// its production-wired handler in probes_handler_readmodel_test.go, which
// records the readiness, scope and watermark reads the handler's other ports
// add; the store-level calls keep the scoped and filter-heavy shapes a
// handler request does not reach.
//
// platform_impact.cloud_resource_list is probed through its production handler
// (probes_handler_l4_facts_test.go): its list statement re-reads the source fact
// by fact id with no kind predicate, a pinned kind-free read (kind_free.go).
func pgProbes3() []probe {
	const catalog = "service_catalog.correlations.list"
	catalogRun := func(filter service.CatalogCorrelationFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, r *audit.Recorder) {
			filter.Limit = 10
			store := service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(r)
			_, _ = store.ListServiceCatalogCorrelations(ctx, filter)
		}
	}
	return []probe{
		{catalog, "scope anchored", catalogRun(service.CatalogCorrelationFilter{ScopeID: "scope:a"})},
		{catalog, "all filters, granted", catalogRun(service.CatalogCorrelationFilter{
			ScopeID: "scope:a", Provider: "p", EntityRef: "e", RepositoryID: "repository:r", ServiceID: "s", WorkloadID: "w",
			OwnerRef: "o", Outcome: "x", DriftStatus: "d", AfterCorrelationID: "c0",
			AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"},
		})},
		{catalog, "local descriptor evidence", func(ctx context.Context, r *audit.Recorder) {
			_, _ = service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(r).
				ListServiceCatalogLocalDescriptorEvidence(ctx, "repository:r", 10)
		}},
		{"iac_inventory.resources.list", "search", func(ctx context.Context, r *audit.Recorder) {
			_, _ = iac.NewPostgresIaCInventoryStoreWithReadStore(r).SearchActive(ctx,
				iac.InventorySearch{Kind: "resource", Query: "q", Limit: 10}, querycontract.RepositoryAccessFilter{})
		}},
		{"iac_inventory.resources.list", "summary", func(ctx context.Context, r *audit.Recorder) {
			_, _ = iac.NewPostgresIaCInventoryStoreWithReadStore(r).Summary(ctx, querycontract.RepositoryAccessFilter{}, 10)
		}},
		{"iac_quality.dead_iac", "cleanup findings", func(ctx context.Context, r *audit.Recorder) {
			store := iac.NewPostgresIaCReachabilityStoreWithReadStore(r)
			_, _ = store.ListLatestCleanupFindings(ctx, []string{"repository:r"}, []string{"terraform"}, true, 10, 0)
			_, _ = store.CountLatestCleanupFindings(ctx, []string{"repository:r"}, []string{"terraform"}, true)
			_, _ = store.HasLatestRows(ctx, []string{"repository:r"}, []string{"terraform"})
		}},
		{"semantic_search.curated_retrieval", "index search", func(ctx context.Context, r *audit.Recorder) {
			_, _ = semanticsearch.NewPostgresSemanticSearchIndexStoreWithReadStore(r).Search(ctx, semanticsearch.SemanticSearchIndexQuery{
				Request: searchretrieval.Request{Query: "q", Scope: searchretrieval.Scope{RepoID: "repository:r"}, Limit: 10},
				ScopeID: "scope:a", RepoID: "repository:r",
			})
		}},
	}
}
