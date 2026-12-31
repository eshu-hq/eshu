// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func assertOwnership(t *testing.T, got Bridges, want []k8sstore.OwnershipRow) {
	t.Helper()
	if !reflect.DeepEqual(got.Ownership, want) {
		t.Fatalf("Ownership =\n%+v\nwant\n%+v", got.Ownership, want)
	}
}

func ownershipRow(cluster, object, repo, source, app string) k8sstore.OwnershipRow {
	return k8sstore.OwnershipRow{ClusterID: cluster, ObjectID: object, OwningRepoID: repo, OwnershipSource: source, GitOpsApplicationUID: app}
}

// multiSourceApp builds one local app whose sources are urls (first also repo_url).
func multiSourceApp(t *testing.T, cluster, id, name string, urls ...string) facts.Envelope {
	t.Helper()
	sources := make([]any, 0, len(urls))
	for _, u := range urls {
		sources = append(sources, map[string]any{"repo_url": u})
	}
	return argoAppInCluster(t, cluster, id, "argocd", name, argoApplicationsGVR, urls[0], map[string]any{"sources": sources})
}

func TestOwnershipDeploysFromAndGitOpsDeploysFrom(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, nil)
	// No workload instance: the workload falls back to its app's single repo.
	got := resolve(t, bindsLookup(), snapshot)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-1", "repo-payments", OwnershipSourceDeploysFrom, "app-1"),
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceGitOpsDeploysFrom, "app-1"),
	})
	if len(got.OwnershipSkipped) != 0 {
		t.Fatalf("OwnershipSkipped = %v, want none", got.OwnershipSkipped)
	}
}

func TestOwnershipBindsLiveWorkloadWins(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, nil)
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-1", "repo-payments", OwnershipSourceDeploysFrom, "app-1"),
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceBindsLiveWorkload, "app-1"),
	})
}

func TestOwnershipMultiRepoFailsClosedUnlessBindsDisambiguates(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		multiSourceApp(t, "c1", "app-multi", "payments",
			"https://github.com/acme/charts.git", "https://github.com/acme/values.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
	)
	repos := []facts.Envelope{
		repoFact("repo-charts", "https://github.com/acme/charts"),
		repoFact("repo-values", "https://github.com/acme/values"),
	}
	got := resolve(t, &fakeLookup{repos: repos}, snapshot)
	if len(got.Ownership) != 0 {
		t.Fatalf("Ownership = %+v, want fail-closed for multi-repo app and workload", got.Ownership)
	}
	if got.OwnershipSkipped[ownershipSkipMultiRepo] != 2 {
		t.Fatalf("OwnershipSkipped = %v, want multi_repo=2 (app + workload)", got.OwnershipSkipped)
	}
	if n := len(bridgeRowsOfType(got, relDeploysFrom)); n != 2 {
		t.Fatalf("DEPLOYS_FROM rows = %d, want 2 (ownership fails closed, edges do not)", n)
	}
	// A unique binding in one of the repos disambiguates the workload only.
	got = resolve(t, &fakeLookup{repos: repos, instances: []WorkloadInstanceCandidate{
		{RepoID: "repo-values", InstanceID: "wi-1", Name: "api", Via: WorkloadInstanceViaRepoID},
	}}, snapshot)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "w-api", "repo-values", OwnershipSourceBindsLiveWorkload, "app-multi"),
	})
	if got.OwnershipSkipped[ownershipSkipMultiRepo] != 1 {
		t.Fatalf("OwnershipSkipped = %v, want multi_repo=1 (app only)", got.OwnershipSkipped)
	}
}

func TestOwnershipToleratesUnresolvedExternalButNotAmbiguousKey(t *testing.T) {
	t.Parallel()
	repos := []facts.Envelope{
		repoFact("repo-payments", "https://github.com/acme/payments"),
		repoFact("repo-fork-a", "https://github.com/acme/forked"),
		repoFact("repo-fork-b", "git@github.com:acme/forked.git"),
	}
	tracked := trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil)

	// 1 resolved + 1 unresolved external chart repo: tolerated.
	snapOK := build(t, multiSourceApp(t, "c1", "app-1", "payments",
		"https://github.com/acme/payments.git", "https://charts.example.com/external.git"), tracked)
	got := resolve(t, &fakeLookup{repos: repos}, snapOK)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-1", "repo-payments", OwnershipSourceDeploysFrom, "app-1"),
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceGitOpsDeploysFrom, "app-1"),
	})

	// 1 resolved + 1 ambiguous key: both fail closed.
	snapAmb := build(t, multiSourceApp(t, "c1", "app-1", "payments",
		"https://github.com/acme/payments.git", "https://github.com/acme/forked.git"), tracked)
	got = resolve(t, &fakeLookup{repos: repos}, snapAmb)
	if len(got.Ownership) != 0 || got.OwnershipSkipped[ownershipSkipAmbiguous] != 2 {
		t.Fatalf("Ownership=%+v skipped=%v, want none + ambiguous=2", got.Ownership, got.OwnershipSkipped)
	}
	// Unless the binding uniquely wins.
	got = resolve(t, &fakeLookup{repos: repos, instances: []WorkloadInstanceCandidate{
		{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Via: WorkloadInstanceViaRepoID},
	}}, snapAmb)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceBindsLiveWorkload, "app-1"),
	})
	if got.OwnershipSkipped[ownershipSkipAmbiguous] != 1 {
		t.Fatalf("OwnershipSkipped = %v, want ambiguous=1 (app only)", got.OwnershipSkipped)
	}
}

func TestOwnershipHubAndSpokeAndHubAmbiguousKey(t *testing.T) {
	t.Parallel()
	spoke := build(t, trackedPodInCluster(t, "spoke-a", "w-api", "api",
		map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil))
	hub := argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR,
		"https://github.com/acme/payments.git", map[string]any{"destination_cluster_id": "spoke-a"})
	repos := []facts.Envelope{
		repoFact("repo-payments", "https://github.com/acme/payments"),
		repoFact("repo-fork-a", "https://github.com/acme/forked"),
		repoFact("repo-fork-b", "git@github.com:acme/forked.git"),
	}
	got := resolve(t, &fakeLookup{gitopsApps: []facts.Envelope{hub}, repos: repos}, spoke)
	// Workload row on the spoke cluster; no deploys_from row for the hub app.
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("spoke-a", "w-api", "repo-payments", OwnershipSourceGitOpsDeploysFrom, "hub-app"),
	})

	hubAmb := argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR,
		"https://github.com/acme/payments.git", map[string]any{
			"destination_cluster_id": "spoke-a",
			"sources": []any{
				map[string]any{"repo_url": "https://github.com/acme/payments.git"},
				map[string]any{"repo_url": "https://github.com/acme/forked.git"},
			},
		})
	got = resolve(t, &fakeLookup{gitopsApps: []facts.Envelope{hubAmb}, repos: repos}, spoke)
	if len(got.Ownership) != 0 || got.OwnershipSkipped[ownershipSkipAmbiguous] != 1 {
		t.Fatalf("hub ambiguous: Ownership=%+v skipped=%v, want none + ambiguous=1", got.Ownership, got.OwnershipSkipped)
	}
}

func TestOwnershipApplicationSetAndNoOwnsPropagation(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		argoApp(t, "appset-1", "argocd", "fleet", "argoproj.io/v1alpha1/applicationsets", "https://github.com/acme/payments.git"),
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		trackedPod(t, "w-child", "child", nil, nil), // no SYNCS: owned child gets nothing
		rel(t, "r-owns", "owner_reference", "w-api", "w-child"),
	)
	got := resolve(t, bindsLookup(), snapshot)
	// ApplicationSets are generator templates excluded from
	// KubernetesGitOpsApplication graph nodes, so only concrete Applications
	// and directly synced workloads emit ownership rows.
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-1", "repo-payments", OwnershipSourceDeploysFrom, "app-1"),
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceGitOpsDeploysFrom, "app-1"),
	})
}

// TestOwnershipGraphReproducibility proves every row can be rebuilt from
// this generation's bridge edges and the syncing app's DEPLOYS_FROM set.
func TestOwnershipGraphReproducibility(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		multiSourceApp(t, "c1", "app-multi", "payments",
			"https://github.com/acme/charts.git", "https://github.com/acme/values.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		argoApp(t, "app-1", "argocd", "billing", argoApplicationsGVR, "https://github.com/acme/payments.git"),
		trackedPod(t, "w-bill", "bill", map[string]any{"argocd.argoproj.io/tracking-id": "billing:apps/Deployment:payments/bill"}, nil),
	)
	instances := []WorkloadInstanceCandidate{
		{RepoID: "repo-values", InstanceID: "wi-api", Name: "api", Via: WorkloadInstanceViaRepoID},
	}
	got := resolve(t, &fakeLookup{
		repos: []facts.Envelope{
			repoFact("repo-charts", "https://github.com/acme/charts"),
			repoFact("repo-values", "https://github.com/acme/values"),
			repoFact("repo-payments", "https://github.com/acme/payments"),
		},
		instances: instances,
	}, snapshot)
	if len(got.Ownership) == 0 {
		t.Fatal("want ownership rows")
	}
	deploysFrom := map[string]map[string]bool{} // app -> repos
	syncs := map[string]string{}                // workload -> app
	bindsInstance := map[string]string{}        // workload -> instance
	for _, row := range got.Rows {
		switch rowString(row, "relationship_type") {
		case relDeploysFrom:
			if deploysFrom[rowString(row, "source_uid")] == nil {
				deploysFrom[rowString(row, "source_uid")] = map[string]bool{}
			}
			deploysFrom[rowString(row, "source_uid")][rowString(row, "target_key")] = true
		case relSyncsResource:
			syncs[rowString(row, "target_key")] = rowString(row, "source_uid")
		case relBindsLiveWorkload:
			bindsInstance[rowString(row, "source_uid")] = rowString(row, "target_key")
		}
	}
	instanceRepo := map[string]string{}
	for _, in := range instances {
		instanceRepo[in.InstanceID] = in.RepoID
	}
	for _, row := range got.Ownership {
		switch row.OwnershipSource {
		case OwnershipSourceDeploysFrom:
			if row.ObjectID != row.GitOpsApplicationUID || !deploysFrom[row.ObjectID][row.OwningRepoID] {
				t.Errorf("deploys_from row %+v not reproducible from DEPLOYS_FROM edges %v", row, deploysFrom)
			}
		case OwnershipSourceGitOpsDeploysFrom:
			if syncs[row.ObjectID] != row.GitOpsApplicationUID || !deploysFrom[row.GitOpsApplicationUID][row.OwningRepoID] {
				t.Errorf("gitops row %+v not reproducible: syncs=%v deploys=%v", row, syncs, deploysFrom)
			}
		case OwnershipSourceBindsLiveWorkload:
			inst := bindsInstance[row.ObjectID]
			if syncs[row.ObjectID] != row.GitOpsApplicationUID || instanceRepo[inst] != row.OwningRepoID ||
				!deploysFrom[row.GitOpsApplicationUID][row.OwningRepoID] {
				t.Errorf("binds row %+v not reproducible: syncs=%v binds=%v deploys=%v", row, syncs, bindsInstance, deploysFrom)
			}
		default:
			t.Errorf("unknown ownership source %q", row.OwnershipSource)
		}
	}
}

// TestOwnershipTemplatedExtraSourceTolerated pins that a multi-source
// application with one concrete resolved repository and one generator
// template URL ({{...}}) still emits deploys_from / gitops_deploys_from,
// matching DEPLOYS_FROM graph edges and the unresolved-extra-key rule.
func TestOwnershipTemplatedExtraSourceTolerated(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		multiSourceApp(t, "c1", "app-tmpl", "payments",
			"https://github.com/acme/payments.git", "https://github.com/acme/{{path.basename}}.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
	)
	got := resolve(t, &fakeLookup{
		repos: []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")},
	}, snapshot)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-tmpl", "repo-payments", OwnershipSourceDeploysFrom, "app-tmpl"),
		ownershipRow("c1", "w-api", "repo-payments", OwnershipSourceGitOpsDeploysFrom, "app-tmpl"),
	})
}

func TestOwnershipSortedByClusterThenObjectID(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		argoAppInCluster(t, "c2", "app-a", "argocd", "billing", argoApplicationsGVR, "https://github.com/acme/payments.git", nil),
		argoAppInCluster(t, "c1", "app-z", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", nil),
	)
	got := resolve(t, &fakeLookup{
		repos: []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")},
	}, snapshot)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("c1", "app-z", "repo-payments", OwnershipSourceDeploysFrom, "app-z"),
		ownershipRow("c2", "app-a", "repo-payments", OwnershipSourceDeploysFrom, "app-a"),
	})
}

func TestOwnershipFallbackBindsLiveWorkloadDisambiguatesMultiRepoApp(t *testing.T) {
	t.Parallel()
	spoke := build(t,
		trackedPodInCluster(t, "spoke-b-qa", "w-billing-qa", "billing-api",
			map[string]any{"argocd.argoproj.io/tracking-id": "billing-api-spoke-b-qa:apps/Deployment:billing/billing-api"}, nil),
	)
	hubApp := argoAppInCluster(t, "hub-prod", "app-billing-qa", "argocd", "billing-api-spoke-b-qa", argoApplicationsGVR,
		"https://github.com/acme/gitops-config.git", map[string]any{
			"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
			"destination_name":   "spoke-b-qa",
			"sources": []any{
				map[string]any{"repo_url": "https://github.com/acme/gitops-config.git"},
				map[string]any{"repo_url": "https://github.com/acme/helm-charts.git"},
			},
		})
	got := resolve(t, &fakeLookup{
		gitopsApps: []facts.Envelope{hubApp},
		repos: []facts.Envelope{
			repoFact("repo-gitops-config", "https://github.com/acme/gitops-config"),
			repoFact("repo-helm-charts", "https://github.com/acme/helm-charts"),
			repoFact("repo-billing-api", "https://github.com/acme/billing-api"),
		},
		instances: []WorkloadInstanceCandidate{
			{RepoID: "repo-billing-api", InstanceID: "wi-billing-qa", Name: "billing-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		},
	}, spoke)
	assertOwnership(t, got, []k8sstore.OwnershipRow{
		ownershipRow("spoke-b-qa", "w-billing-qa", "repo-billing-api", OwnershipSourceBindsLiveWorkload, "app-billing-qa"),
	})
	if got.OwnershipSkipped[ownershipSkipMultiRepo] != 0 {
		t.Fatalf("OwnershipSkipped = %v, want 0 multi_repo skips when BINDS_LIVE_WORKLOAD uniquely bound repo-billing-api", got.OwnershipSkipped)
	}
}
