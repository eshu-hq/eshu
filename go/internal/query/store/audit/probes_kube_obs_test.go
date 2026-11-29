// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// kubernetesObservabilityProbes drives the Kubernetes and observability
// coverage correlation lists. Both pick a scoped statement when the caller is
// not an all-scopes caller, so the grant is its own variant; the payload filters
// only change bind arguments.
func kubernetesObservabilityProbes() []probe {
	const kube = "kubernetes.correlations.list"
	const coverageList = "observability.coverage.correlations.list"
	kubeRun := func(filter kubernetes.CorrelationFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = kubernetes.NewPostgresCorrelationStoreWithReadStore(recorder).ListKubernetesCorrelations(ctx, filter)
		}
	}
	coverageRun := func(filter coverage.CorrelationFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = coverage.NewPostgresCorrelationStoreWithReadStore(recorder).ListObservabilityCoverageCorrelations(ctx, filter)
		}
	}
	return []probe{
		{kube, "cluster anchored, all scopes", kubeRun(kubernetes.CorrelationFilter{ClusterID: "cluster:c", Limit: 10, AllScopes: true})},
		{kube, "all payload filters, all scopes", kubeRun(kubernetes.CorrelationFilter{
			ScopeID: "scope:a", ClusterID: "cluster:c", WorkloadObjectID: "w", Namespace: "ns", ImageRef: "registry/app:1",
			SourceDigest: "sha256:d", Outcome: "exact", DriftKind: "image", AfterCorrelationID: "fact:1", Limit: 10, AllScopes: true,
		})},
		{kube, "scoped grant", kubeRun(kubernetes.CorrelationFilter{
			Namespace: "ns", Limit: 10, AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"},
		})},
		{coverageList, "provider anchored, all scopes", coverageRun(coverage.CorrelationFilter{Provider: "grafana", Limit: 10, AllScopes: true})},
		{coverageList, "all payload filters, all scopes", coverageRun(coverage.CorrelationFilter{
			ScopeID: "scope:a", Provider: "grafana", CoverageSignal: "metrics", ObservabilityObjectRef: "ref", TargetUID: "uid",
			TargetServiceRef: "svc", Outcome: "exact", CoverageStatus: "covered", SourceClass: "declared", ResourceClass: "workload",
			AfterCorrelationID: "fact:1", Limit: 10, AllScopes: true,
		})},
		{coverageList, "scoped grant", coverageRun(coverage.CorrelationFilter{
			Provider: "grafana", Limit: 10, AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"},
		})},
	}
}
