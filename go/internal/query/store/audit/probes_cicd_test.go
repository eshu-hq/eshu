// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// cicdProbes drives the CI/CD run-correlation read models. The list and the
// aggregate each issue one statement shape whatever the filter, so the variants
// are the grant branches (bind arguments only) and the response-reaching reads
// beside the page: the collector-readiness probe on an empty list page, and the
// per-dimension bucket statements behind the count total.
func cicdProbes() []probe {
	const list = "ci_cd.run_correlations.list"
	const aggregate = "ci_cd.run_correlations.aggregate"
	listFilter := func(mutate func(*querycontract.CICDRunCorrelationFilter)) querycontract.CICDRunCorrelationFilter {
		filter := querycontract.CICDRunCorrelationFilter{RepositoryID: "repository:r", Limit: 10}
		if mutate != nil {
			mutate(&filter)
		}
		return filter
	}
	aggFilter := func(mutate func(*cicd.RunCorrelationAggregateFilter)) cicd.RunCorrelationAggregateFilter {
		filter := cicd.RunCorrelationAggregateFilter{RepositoryID: "repository:r"}
		if mutate != nil {
			mutate(&filter)
		}
		return filter
	}
	runList := func(mutate func(*querycontract.CICDRunCorrelationFilter)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = cicd.NewPostgresRunCorrelationStoreWithReadStore(recorder).
				ListCICDRunCorrelations(ctx, listFilter(mutate))
		}
	}
	runAggregate := func(mutate func(*cicd.RunCorrelationAggregateFilter)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			// The total answers a non-zero count so the bucket statements behind it run.
			recorder.Rows = canned(cannedRead{"SELECT COUNT(*) AS total\nFROM fact_records AS fact", row(sql.NullInt64{Int64: 1, Valid: true})})
			store := cicd.NewPostgresRunCorrelationAggregateStoreWithReadStore(recorder)
			_, _ = store.CountRunCorrelations(ctx, aggFilter(mutate))
			for _, dimension := range []cicd.RunCorrelationInventoryDimension{
				cicd.RunCorrelationInventoryByOutcome, cicd.RunCorrelationInventoryByEnvironment,
				cicd.RunCorrelationInventoryByRepository, cicd.RunCorrelationInventoryByProvider,
			} {
				_, _ = store.RunCorrelationInventory(ctx, aggFilter(mutate), dimension, 10, 0)
			}
		}
	}
	return []probe{
		{list, "repository anchored", runList(nil)},
		{list, "scope anchored, granted", runList(func(f *querycontract.CICDRunCorrelationFilter) {
			f.ScopeID, f.AllowedScopeIDs, f.AllowedRepositoryIDs = "scope:a", []string{"scope:a"}, []string{"repository:r"}
		})},
		{list, "all payload filters", runList(func(f *querycontract.CICDRunCorrelationFilter) {
			f.CommitSHA, f.Provider, f.ProviderRunID, f.ArtifactDigest = "abc", "github", "1", "sha256:d"
			f.ImageRef, f.Environment, f.Outcome, f.AfterCorrelationID = "registry/app:1", "prod", "success", "fact:1"
		})},
		{list, "empty page, collector readiness", func(ctx context.Context, recorder *audit.Recorder) {
			// An empty page asks whether a CI/CD collector is configured before
			// the response carries its collector_readiness envelope.
			_, _ = query.NewPostgresCollectorListReadinessStoreWithReadStore(recorder).
				CollectorConfigured(ctx, scope.CollectorCICDRun)
		}},
		{aggregate, "count and inventory", runAggregate(nil)},
		{aggregate, "count and inventory, granted", runAggregate(func(f *cicd.RunCorrelationAggregateFilter) {
			f.ScopeID, f.AllowedScopeIDs, f.AllowedRepositoryIDs = "scope:a", []string{"scope:a"}, []string{"repository:r"}
		})},
	}
}
