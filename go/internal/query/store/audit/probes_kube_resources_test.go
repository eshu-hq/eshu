// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// kubernetesLiveProbes drives the live Kubernetes object store behind the
// resource list, the grouped summary, and the topology anchor lookup. The
// grant picks the statement's scope predicate, and the repo binding swaps in
// the exact (cluster_id, object_id) pair predicate, so each is a variant.
func kubernetesLiveProbes() []probe {
	const (
		list     = "kubernetes.resources.list"
		summary  = "kubernetes.resources.summary"
		topology = "kubernetes.topology.get"
	)
	all := kubernetes.ResourceGrant{AllScopes: true}
	scoped := kubernetes.ResourceGrant{AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"}}
	every := kubernetes.ResourceMatch{
		ClusterID: "c", Namespace: "ns", Kind: "Pod", Query: "web", ImageRef: "registry/app:1",
		ServiceAccount: "sa", NodeName: "n", WorkloadID: "w", Environment: "prod",
		LabelKey: "app", LabelValue: "web", HasLabel: true,
	}
	repo := kubernetes.ResourceMatch{RepoID: "repository:r", RepoObjectKeys: []kubernetes.ObjectKey{{ClusterID: "c", ObjectID: "o"}}}
	store := func(recorder *audit.Recorder) kubernetes.PostgresLiveObjectStore {
		return kubernetes.NewPostgresLiveObjectStoreWithReadStore(recorder)
	}
	listRun := func(filter kubernetes.ResourceFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = store(recorder).ListLiveObjects(ctx, filter)
		}
	}
	summaryRun := func(filter kubernetes.ResourceSummaryFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = store(recorder).SummarizeLiveObjects(ctx, filter)
		}
	}
	lookupRun := func(lookup kubernetes.LiveObjectLookup) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = store(recorder).LookupLiveObjects(ctx, lookup)
		}
	}
	return []probe{
		{list, "browse, all scopes", listRun(kubernetes.ResourceFilter{Grant: all, Limit: 10})},
		{list, "every filter with cursor, scoped grant", listRun(kubernetes.ResourceFilter{
			Match: every, Grant: scoped, Limit: 10,
			After: &kubernetes.ResourceKeyset{ClusterID: "c", Namespace: "ns", Kind: "Pod", Name: "web", ObjectID: "o"},
		})},
		{list, "repo binding pairs, scoped grant", listRun(kubernetes.ResourceFilter{Match: repo, Grant: scoped, Limit: 10})},
		{summary, "group by kind, all scopes", summaryRun(kubernetes.ResourceSummaryFilter{Grant: all, GroupBy: kubernetes.GroupByKind, Limit: 10})},
		{summary, "group by environment, every filter, scoped grant", summaryRun(kubernetes.ResourceSummaryFilter{
			Match: every, Grant: scoped, GroupBy: kubernetes.GroupByEnvironment, Limit: 10,
		})},
		{topology, "anchor by object id, scoped grant", lookupRun(kubernetes.LiveObjectLookup{ObjectID: "o", Grant: scoped, Limit: 2})},
		{topology, "anchor by object and cluster, all scopes", lookupRun(kubernetes.LiveObjectLookup{ObjectID: "o", ClusterID: "c", Grant: all, Limit: 2})},
	}
}
