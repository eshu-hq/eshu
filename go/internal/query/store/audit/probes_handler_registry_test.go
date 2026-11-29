// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	packageregistry "github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// registryHandlerProbes drives the package registry routes. The handler reads
// the graph for identity, versions, dependencies and chains, and the aggregate
// store counts packages from the graph.
func registryHandlerProbes() []handlerProbe {
	route := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) {
			h := &packageregistry.Handler{
				Neo4j:        graph,
				Aggregates:   packageregistry.NewGraphAggregateStore(graph),
				Correlations: packageregistry.NewPostgresCorrelationStoreWithReadStore(sql),
			}
			serve(ctx, h.Mount, target, "")
		}}
	}
	return []handlerProbe{
		route("package_registry.packages.list", "by ecosystem", "/api/v0/package-registry/packages?ecosystem=npm&limit=10"),
		route("package_registry.versions.list", "by package", "/api/v0/package-registry/versions?package_id=pkg:p&limit=10"),
		route("package_registry.dependencies.list", "by package", "/api/v0/package-registry/dependencies?package_id=pkg:p&limit=10"),
		route("package_registry.dependency_chains.list", "by repository", "/api/v0/package-registry/dependency-chains?repository_id=repository:r&limit=10"),
		route("package_registry.correlations.list", "by package", "/api/v0/package-registry/correlations?package_id=pkg:p&limit=10"),
		route("package_registry.packages.aggregate", "count", "/api/v0/package-registry/packages/count?ecosystem=npm"),
		route("package_registry.packages.aggregate", "inventory", "/api/v0/package-registry/packages/inventory?ecosystem=npm&group_by=ecosystem&limit=10"),
	}
}
