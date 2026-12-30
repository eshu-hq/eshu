// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const argoApplicationsGVR = "argoproj.io/v1alpha1/applications"

func argoApp(t *testing.T, id, namespace, name, gvr, repoURL string) facts.Envelope {
	t.Helper()
	return argoAppInCluster(t, "c1", id, namespace, name, gvr, repoURL, nil)
}

func argoAppInCluster(t *testing.T, cluster, id, namespace, name, gvr, repoURL string, extra map[string]any) facts.Envelope {
	t.Helper()
	payload := map[string]any{
		"object_id": id, "cluster_id": cluster, "namespace": namespace, "name": name,
		"group_version_resource": gvr, "controller_kind": "argocd", "repo_url": repoURL,
	}
	for k, v := range extra {
		payload[k] = v
	}
	return envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-"+id, payload)
}

func trackedPod(t *testing.T, id, name string, annotations, labels map[string]any) facts.Envelope {
	t.Helper()
	return trackedPodInCluster(t, "c1", id, name, annotations, labels)
}

func trackedPodInCluster(t *testing.T, cluster, id, name string, annotations, labels map[string]any) facts.Envelope {
	t.Helper()
	payload := map[string]any{"object_id": id, "cluster_id": cluster, "namespace": "payments", "name": name}
	if annotations != nil {
		payload["annotations"] = annotations
	}
	if labels != nil {
		payload["labels"] = labels
	}
	return envelope(t, cloud.KubernetesPodTemplateFactKind, "f-"+id, payload)
}

func bridgeRowsOfType(got Bridges, relType string) []map[string]any {
	var out []map[string]any
	for _, row := range got.Rows {
		if rowString(row, "relationship_type") == relType {
			out = append(out, row)
		}
	}
	return out
}

func TestArgoSyncsResolveByTrackingAnnotationThenInstanceLabel(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		argoApp(t, "app-ns", "argocd", "web", argoApplicationsGVR, ""),
		argoApp(t, "app-team", "team-a", "web", argoApplicationsGVR, ""),
		argoApp(t, "app-api", "argocd", "api", argoApplicationsGVR, ""),
		argoApp(t, "appset-api", "argocd", "worker", "argoproj.io/v1alpha1/applicationsets", ""),
		trackedPod(t, "w-tracked", "api", map[string]any{"argocd.argoproj.io/tracking-id": "api:apps/Deployment:payments/api"}, nil),
		trackedPod(t, "w-any-ns", "web", map[string]any{"argocd.argoproj.io/tracking-id": "team-a_web:apps/Deployment:payments/web"}, nil),
		trackedPod(t, "w-label", "api-2", nil, map[string]any{"app.kubernetes.io/instance": "api"}),
		trackedPod(t, "w-ambiguous", "web-2", nil, map[string]any{"app.kubernetes.io/instance": "web"}),
		trackedPod(t, "w-appset", "worker", nil, map[string]any{"app.kubernetes.io/instance": "worker"}),
		trackedPod(t, "w-untracked", "batch", nil, nil),
	)
	if len(snapshot.Edges) != 0 {
		t.Fatalf("SYNCS_RESOURCE must not be emitted in Snapshot.Edges: %v", snapshot.Edges)
	}
	got := resolve(t, &fakeLookup{}, snapshot)
	assertBridges(t, got,
		wantBridge{relSyncsResource, "app-api", "w-label", resolutionArgoInstance},
		wantBridge{relSyncsResource, "app-api", "w-tracked", resolutionArgoTracking},
		wantBridge{relSyncsResource, "app-team", "w-any-ns", resolutionArgoTracking},
	)
	if got.Skipped[skipAmbiguous] != 1 || got.Skipped[skipUnresolved] != 1 {
		t.Errorf("skipped = %v, want one ambiguous app name and one ApplicationSet-only reference", got.Skipped)
	}
	if srcs := got.Sources[gitOpsApplicationLabel]; len(srcs) != 3 {
		t.Errorf("bridge gitops sources = %v, want the 3 concrete applications (ApplicationSet excluded)", srcs)
	}
	if srcs := got.Sources[workloadLabel]; len(srcs) != 6 {
		t.Errorf("bridge workload sources = %v, want every workload for the inbound desired-set retract", srcs)
	}
}

func TestArgoSyncsHubAndSpokeCrossClusterAdmissionMatrix(t *testing.T) {
	t.Parallel()

	t.Run("explicit destination_cluster_id binds both tracking annotation and instance label", func(t *testing.T) {
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-a", "w-tracked", "api",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
			trackedPodInCluster(t, "spoke-a", "w-inst", "worker",
				nil, map[string]any{"app.kubernetes.io/instance": "payments"}),
		)
		lookup := &fakeLookup{
			gitopsApps: []facts.Envelope{
				argoAppInCluster(t, "hub", "hub-app-a", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
					"destination_server":     "https://eks-a.us-east-1.eks.amazonaws.com",
					"destination_cluster_id": "spoke-a",
				}),
				// Hard-excluded: targets another spoke.
				argoAppInCluster(t, "hub", "hub-app-b", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
					"destination_server":     "https://eks-b.us-east-1.eks.amazonaws.com",
					"destination_cluster_id": "spoke-b",
				}),
				// Hard-excluded: hub in-cluster app derives destination_cluster_id=hub.
				argoAppInCluster(t, "hub", "hub-app-local", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
					"destination_server": "https://kubernetes.default.svc",
				}),
			},
			repos: []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")},
			instances: []WorkloadInstanceCandidate{
				{RepoID: "repo-payments", InstanceID: "wi-api", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
				{RepoID: "repo-payments", InstanceID: "wi-worker", Name: "worker", Environment: "prod", Via: WorkloadInstanceViaRepoID},
			},
		}
		got := resolve(t, lookup, spokeSnap)
		assertBridges(t, got,
			wantBridge{relBindsLiveWorkload, "w-inst", "wi-worker", resolutionRepoWorkloadName + resolutionEnvUnboundSuffix},
			wantBridge{relBindsLiveWorkload, "w-tracked", "wi-api", resolutionRepoWorkloadName + resolutionEnvUnboundSuffix},
			wantBridge{relSyncsResource, "hub-app-a", "w-inst", resolutionArgoInstance},
			wantBridge{relSyncsResource, "hub-app-a", "w-tracked", resolutionArgoTracking},
		)
		// Spoke MUST NOT emit DEPLOYS_FROM for hub's cross-scope application.
		if deploys := bridgeRowsOfType(got, relDeploysFrom); len(deploys) != 0 {
			t.Fatalf("spoke emitted DEPLOYS_FROM for hub app: %v", deploys)
		}
	})

	t.Run("explicit destination_name equals workload cluster binds cleanly", func(t *testing.T) {
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-prod", "w-api", "api",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		)
		lookup := &fakeLookup{gitopsApps: []facts.Envelope{
			argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
				"destination_server": "https://eks.spoke-prod.example.com",
				"destination_name":   "spoke-prod",
			}),
		}}
		got := resolve(t, lookup, spokeSnap)
		assertBridges(t, got, wantBridge{relSyncsResource, "hub-app", "w-api", resolutionArgoTracking})
	})

	t.Run("external destination without cluster_id binds tracking annotation cross-cluster but never bare instance label", func(t *testing.T) {
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-a", "w-tracked", "api",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
			trackedPodInCluster(t, "spoke-a", "w-inst", "worker",
				nil, map[string]any{"app.kubernetes.io/instance": "payments"}),
		)
		lookup := &fakeLookup{gitopsApps: []facts.Envelope{
			argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
				"destination_server": "https://12345.gr7.us-east-1.eks.amazonaws.com",
			}),
		}}
		got := resolve(t, lookup, spokeSnap)
		assertBridges(t, got, wantBridge{relSyncsResource, "hub-app", "w-tracked", resolutionArgoTrackingCrossCluster})
		if got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("skipped = %v, want 1 unresolved for bare instance label cross-cluster", got.Skipped)
		}
	})

	t.Run("two external candidates or explicit plus external fail closed as ambiguous", func(t *testing.T) {
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-a", "w-two-ext", "api",
				map[string]any{"argocd.argoproj.io/tracking-id": "two-ext:apps/Deployment:payments/api"}, nil),
			trackedPodInCluster(t, "spoke-a", "w-exp-ext", "web",
				map[string]any{"argocd.argoproj.io/tracking-id": "exp-ext:apps/Deployment:payments/web"}, nil),
			trackedPodInCluster(t, "spoke-a", "w-two-exp", "job",
				map[string]any{"argocd.argoproj.io/tracking-id": "two-exp:apps/Deployment:payments/job"}, nil),
		)
		lookup := &fakeLookup{gitopsApps: []facts.Envelope{
			argoAppInCluster(t, "hub-1", "ext-1", "argocd", "two-ext", argoApplicationsGVR, "", map[string]any{"destination_server": "https://eks-1.example.com"}),
			argoAppInCluster(t, "hub-2", "ext-2", "argocd", "two-ext", argoApplicationsGVR, "", map[string]any{"destination_server": "https://eks-2.example.com"}),

			argoAppInCluster(t, "hub-1", "exp-1", "argocd", "exp-ext", argoApplicationsGVR, "", map[string]any{"destination_cluster_id": "spoke-a"}),
			argoAppInCluster(t, "hub-2", "ext-3", "argocd", "exp-ext", argoApplicationsGVR, "", map[string]any{"destination_server": "https://eks-3.example.com"}),

			argoAppInCluster(t, "hub-1", "exp-a", "argocd", "two-exp", argoApplicationsGVR, "", map[string]any{"destination_cluster_id": "spoke-a"}),
			argoAppInCluster(t, "hub-2", "exp-b", "argocd", "two-exp", argoApplicationsGVR, "", map[string]any{"destination_cluster_id": "spoke-a"}),
		}}
		got := resolve(t, lookup, spokeSnap)
		if len(got.Rows) != 0 || got.Skipped[skipAmbiguous] != 3 {
			t.Fatalf("rows = %v skipped = %v, want 0 rows and 3 ambiguous skips", got.Rows, got.Skipped)
		}
	})

	t.Run("hub app with no destination never cross-cluster binds to spoke", func(t *testing.T) {
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-a", "w-tracked", "api",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		)
		lookup := &fakeLookup{gitopsApps: []facts.Envelope{
			argoAppInCluster(t, "hub", "hub-legacy", "argocd", "payments", argoApplicationsGVR, "", nil),
		}}
		got := resolve(t, lookup, spokeSnap)
		if len(got.Rows) != 0 || got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("rows = %v skipped = %v, want 0 rows and 1 unresolved", got.Rows, got.Skipped)
		}
	})

	t.Run("cross-scope dedupe: in-snapshot wins and latest observed_at wins regardless of order", func(t *testing.T) {
		inSnap := argoAppInCluster(t, "c1", "app-shared", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "c1",
		})
		staleCrossSameUID := argoAppInCluster(t, "c1", "app-shared", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "other-cluster",
		})
		staleCrossSameUID.FactID = "f-app-shared-future"
		staleCrossSameUID.ObservedAt = testObserved.Add(time.Hour)

		olderCross := argoAppInCluster(t, "hub", "hub-dup", "argocd", "billing", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "other-cluster",
		})
		newerCross := argoAppInCluster(t, "hub", "hub-dup", "argocd", "billing", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "c1",
		})
		newerCross.FactID = "f-hub-dup-newer"
		newerCross.ObservedAt = testObserved.Add(time.Minute)

		olderArgoNowFlux := argoAppInCluster(t, "hub", "hub-flux", "argocd", "legacy", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "c1",
		})
		newerFlux := argoAppInCluster(t, "hub", "hub-flux", "argocd", "legacy", "kustomize.toolkit.fluxcd.io/v1/kustomizations", "", map[string]any{
			"destination_cluster_id": "c1",
		})
		newerFlux.FactID = "f-hub-flux-newer"
		newerFlux.ObservedAt = testObserved.Add(time.Minute)

		snap := build(t,
			inSnap,
			trackedPodInCluster(t, "c1", "w-pay", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
			trackedPodInCluster(t, "c1", "w-bill", "bill", map[string]any{"argocd.argoproj.io/tracking-id": "billing:apps/Deployment:payments/bill"}, nil),
			trackedPodInCluster(t, "c1", "w-leg", "leg", map[string]any{"argocd.argoproj.io/tracking-id": "legacy:apps/Deployment:payments/leg"}, nil),
		)

		orderA := []facts.Envelope{staleCrossSameUID, olderCross, newerCross, olderArgoNowFlux, newerFlux}
		orderB := []facts.Envelope{newerFlux, olderArgoNowFlux, newerCross, olderCross, staleCrossSameUID}
		gotA := resolve(t, &fakeLookup{gitopsApps: orderA}, snap)
		gotB := resolve(t, &fakeLookup{gitopsApps: orderB}, snap)
		if fmt.Sprintf("%v", gotA) != fmt.Sprintf("%v", gotB) {
			t.Fatalf("cross-scope dedupe depended on order:\nA: %v\nB: %v", gotA, gotB)
		}
		assertBridges(t, gotA,
			wantBridge{relSyncsResource, "app-shared", "w-pay", resolutionArgoTracking},
			wantBridge{relSyncsResource, "hub-dup", "w-bill", resolutionArgoTracking},
		)
		if gotA.Skipped[skipUnresolved] != 1 {
			t.Fatalf("skipped = %v, want 1 unresolved for hub-flux overridden by non-Argo GVR", gotA.Skipped)
		}
	})
}

// TestArgoSyncsNodeRowOnlyUIDSuppressesCrossScopeCandidate pins the
// inSnapshotUIDs seed from snapshot node rows: a GitOps application node row
// observed in this snapshot (but carrying no Argo identity in Bridge.ArgoApps)
// must suppress a cross-scope envelope with the same uid, so the cross-scope
// copy can never become a SYNCS_RESOURCE candidate behind the local node's
// back.
func TestArgoSyncsNodeRowOnlyUIDSuppressesCrossScopeCandidate(t *testing.T) {
	t.Parallel()
	snap := build(t,
		trackedPodInCluster(t, "spoke-a", "w-api", "api",
			map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
	)
	if snap.Nodes == nil {
		snap.Nodes = map[string][]map[string]any{}
	}
	snap.Nodes[gitOpsApplicationLabel] = append(snap.Nodes[gitOpsApplicationLabel], map[string]any{"uid": "hub-app"})
	lookup := &fakeLookup{gitopsApps: []facts.Envelope{
		argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
			"destination_cluster_id": "spoke-a",
		}),
	}}
	got := resolve(t, lookup, snap)
	if len(got.Rows) != 0 || got.Skipped[skipUnresolved] != 1 {
		t.Fatalf("rows = %v skipped = %v, want 0 rows and 1 unresolved: the in-snapshot node row must suppress the cross-scope candidate", got.Rows, got.Skipped)
	}
}

// TestArgoSyncsExplicitDestinationArmsNeedNonEmptyEquality pins both
// explicit-destination arms: an empty destination_cluster_id must not count
// as explicit just because it string-equals an empty workload cluster, and a
// destination_name naming a different cluster must not count as explicit
// just because it is non-empty. Either slip would upgrade an external
// candidate to an explicit bind (wrong resolution method, and a bare
// instance label binding cross-cluster).
func TestArgoSyncsExplicitDestinationArmsNeedNonEmptyEquality(t *testing.T) {
	t.Parallel()

	t.Run("empty destination_cluster_id stays external for an empty workload cluster", func(t *testing.T) {
		snap := snapshotWith(map[string][]map[string]any{})
		snap.Bridge.Workloads = []WorkloadIdentity{
			{UID: "w-api", ClusterID: "", Namespace: "payments", Name: "api", ArgoName: "payments", ArgoMethod: resolutionArgoTracking},
		}
		snap.Bridge.ArgoApps = []ArgoApplicationIdentity{
			{UID: "hub-app", ClusterID: "hub", Namespace: "argocd", Name: "payments", DestinationServer: "https://eks.example.com", DestinationName: "elsewhere"},
		}
		got := resolve(t, &fakeLookup{}, snap)
		assertBridges(t, got, wantBridge{relSyncsResource, "hub-app", "w-api", resolutionArgoTrackingCrossCluster})
	})

	t.Run("destination_name of another cluster stays external and never binds a bare instance label", func(t *testing.T) {
		snap := snapshotWith(map[string][]map[string]any{})
		snap.Bridge.Workloads = []WorkloadIdentity{
			{UID: "w-api", ClusterID: "spoke-a", Namespace: "payments", Name: "api", ArgoName: "payments", ArgoMethod: resolutionArgoInstance},
		}
		snap.Bridge.ArgoApps = []ArgoApplicationIdentity{
			{UID: "hub-app", ClusterID: "hub", Namespace: "argocd", Name: "payments", DestinationServer: "https://eks.example.com", DestinationName: "other-spoke"},
		}
		got := resolve(t, &fakeLookup{}, snap)
		if len(got.Rows) != 0 || got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("rows = %v skipped = %v, want 0 rows and 1 unresolved: a foreign destination_name is external, never explicit", got.Rows, got.Skipped)
		}
	})
}

func repoFact(id, remoteURL string) facts.Envelope {
	return facts.Envelope{FactID: "f-" + id, FactKind: "repository", Payload: map[string]any{"repo_id": id, "remote_url": remoteURL}}
}

func gitopsSnapshot(t *testing.T, envs ...facts.Envelope) Snapshot {
	t.Helper()
	return build(t, envs...)
}

func TestDeploysFromMatchesTheCanonicalRemoteURLExactlyOnce(t *testing.T) {
	t.Parallel()
	snapshot := gitopsSnapshot(t,
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "git@github.com:acme/payments.git"),
		argoApp(t, "app-2", "argocd", "dup", argoApplicationsGVR, "https://github.com/acme/forked.git"),
		argoApp(t, "app-3", "argocd", "none", argoApplicationsGVR, "https://github.com/acme/unknown.git"),
		argoApp(t, "app-4", "argocd", "templ", "argoproj.io/v1alpha1/applicationsets", "https://github.com/acme/{{name}}.git"),
	)
	lookup := &fakeLookup{repos: []facts.Envelope{
		repoFact("repo-payments", "https://github.com/acme/payments"),
		repoFact("repo-fork-a", "https://github.com/acme/forked"),
		repoFact("repo-fork-b", "git@github.com:acme/forked.git"),
	}}
	got := resolve(t, lookup, snapshot)
	assertBridges(t, got, wantBridge{relDeploysFrom, "app-1", "repo-payments", resolutionGitOpsRepoURL})
	if got.Skipped[skipAmbiguous] != 1 || got.Skipped[skipUnresolved] != 1 {
		t.Errorf("skipped = %v, want one ambiguous and one unresolved repository", got.Skipped)
	}
}

func TestDeploysFromSupportsMultiSourceAndPerURLTemplateFiltering(t *testing.T) {
	t.Parallel()
	snapshot := gitopsSnapshot(t,
		argoAppInCluster(t, "hub", "app-multi", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/values.git", map[string]any{
			"sources": []any{
				map[string]any{"repo_url": "https://github.com/acme/charts.git"},
				map[string]any{"repo_url": "git@github.com:acme/values.git"}, // dedupes to same canonical key as repo_url
				map[string]any{"repo_url": "https://github.com/acme/{{env}}.git"},
				map[string]any{"repo_url": "https://github.com/acme/%7B%7Bbranch%7D%7D.git"},
			},
		}),
	)
	lookup := &fakeLookup{repos: []facts.Envelope{
		repoFact("repo-charts", "https://github.com/acme/charts"),
		repoFact("repo-values", "https://github.com/acme/values"),
	}}
	got := resolve(t, lookup, snapshot)
	assertBridges(t, got,
		wantBridge{relDeploysFrom, "app-multi", "repo-charts", resolutionGitOpsRepoURL},
		wantBridge{relDeploysFrom, "app-multi", "repo-values", resolutionGitOpsRepoURL},
	)
	if len(got.Skipped) != 0 {
		t.Fatalf("skipped = %v, want template URLs filtered silently without unresolved skips", got.Skipped)
	}
}

func namespaceFact(t *testing.T, name string, labels map[string]any) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesNamespaceFactKind, "f-ns-"+name, map[string]any{
		"object_id": "ns-" + name, "cluster_id": "c1", "namespace": name, "labels": labels,
	})
}

func bindsFixture(t *testing.T, nsLabels map[string]any) Snapshot {
	t.Helper()
	envs := []facts.Envelope{
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
	}
	if nsLabels != nil {
		envs = append(envs, namespaceFact(t, "payments", nsLabels))
	}
	return build(t, envs...)
}

func bindsLookup(instances ...WorkloadInstanceCandidate) *fakeLookup {
	return &fakeLookup{
		repos:     []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")},
		instances: instances,
	}
}

func bindRows(got Bridges) []map[string]any {
	return bridgeRowsOfType(got, relBindsLiveWorkload)
}

func TestBindsLiveWorkloadUsesTheBoundNamespaceEnvironment(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "production"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-prod", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-stage", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-case", Name: "API", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "target_key") != "wi-prod" || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName {
		t.Fatalf("binds = %v, want wi-prod via %s", binds, resolutionRepoWorkloadName)
	}
	// A bound environment with no matching instance never falls back to name only.
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-stage", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 {
		t.Fatalf("binds = %v, want none for an env-bound mismatch", binds)
	}
}

func TestBindsLiveWorkloadDedupesWithRepoIDPrecedence(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "prod"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName {
		t.Fatalf("binds = %v, want one edge under the repo_id method", binds)
	}
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-2", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
	), snapshot)
	if binds := bindRows(got); len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionDeployRepoWorkload {
		t.Fatalf("binds = %v, want the deployment-source method", binds)
	}
}

func TestBindsLiveWorkloadMultiSourcePoolDedupeAndAmbiguity(t *testing.T) {
	t.Parallel()
	spokeSnap := build(t,
		trackedPodInCluster(t, "spoke-a", "w-api", "api",
			map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		envelope(t, cloud.KubernetesNamespaceFactKind, "f-ns-payments", map[string]any{
			"object_id": "ns-payments", "cluster_id": "spoke-a", "namespace": "payments",
			"labels": map[string]any{"environment": "prod"},
		}),
	)
	hubApp := argoAppInCluster(t, "hub", "hub-app", "argocd", "payments", argoApplicationsGVR, "", map[string]any{
		"destination_cluster_id": "spoke-a",
		"sources": []any{
			map[string]any{"repo_url": "https://github.com/acme/deploy-b.git"},
			map[string]any{"repo_url": "https://github.com/acme/deploy-a.git"},
			map[string]any{"repo_url": "https://github.com/acme/app-service.git"},
		},
	})
	repos := []facts.Envelope{
		repoFact("repo-app", "https://github.com/acme/app-service"),
		repoFact("repo-deploy-a", "https://github.com/acme/deploy-a"),
		repoFact("repo-deploy-b", "https://github.com/acme/deploy-b"),
	}

	t.Run("same InstanceID across app repo and deployment repo dedupes with repo_id precedence", func(t *testing.T) {
		got := resolve(t, &fakeLookup{
			gitopsApps: []facts.Envelope{hubApp},
			repos:      repos,
			instances: []WorkloadInstanceCandidate{
				{RepoID: "repo-deploy-b", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
				{RepoID: "repo-app", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
			},
		}, spokeSnap)
		binds := bindRows(got)
		if len(binds) != 1 || rowString(binds[0], "target_key") != "wi-1" ||
			rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName ||
			rowString(binds[0], "match_key") != "repo-app/api" {
			t.Fatalf("binds = %v, want wi-1 via %s from repo-app", binds, resolutionRepoWorkloadName)
		}
	})

	t.Run("same InstanceID across two deployment repos uses deterministic smallest RepoID", func(t *testing.T) {
		gotA := resolve(t, &fakeLookup{
			gitopsApps: []facts.Envelope{hubApp},
			repos:      repos,
			instances: []WorkloadInstanceCandidate{
				{RepoID: "repo-deploy-b", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
				{RepoID: "repo-deploy-a", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
			},
		}, spokeSnap)
		gotB := resolve(t, &fakeLookup{
			gitopsApps: []facts.Envelope{hubApp},
			repos:      repos,
			instances: []WorkloadInstanceCandidate{
				{RepoID: "repo-deploy-a", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
				{RepoID: "repo-deploy-b", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
			},
		}, spokeSnap)
		for name, got := range map[string]Bridges{"B-then-A": gotA, "A-then-B": gotB} {
			binds := bindRows(got)
			if len(binds) != 1 || rowString(binds[0], "match_key") != "repo-deploy-a/api" ||
				rowString(binds[0], "resolution_method") != resolutionDeployRepoWorkload {
				t.Fatalf("%s binds = %v, want deterministic match_key repo-deploy-a/api", name, binds)
			}
		}
	})

	t.Run("two distinct InstanceIDs across multi-source repos stay ambiguous and never rank", func(t *testing.T) {
		got := resolve(t, &fakeLookup{
			gitopsApps: []facts.Envelope{hubApp},
			repos:      repos,
			instances: []WorkloadInstanceCandidate{
				{RepoID: "repo-app", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
				{RepoID: "repo-deploy-a", InstanceID: "wi-2", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
			},
		}, spokeSnap)
		if binds := bindRows(got); len(binds) != 0 || got.Skipped[skipAmbiguous] != 1 {
			t.Fatalf("binds = %v skipped = %v, want 0 binds and 1 ambiguous skip", binds, got.Skipped)
		}
	})
}

func TestBindsLiveWorkloadUnboundEnvironmentNeedsAUniqueName(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "platform-team"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName+resolutionEnvUnboundSuffix {
		t.Fatalf("binds = %v, want the _env_unbound method", binds)
	}
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-2", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 || got.Skipped[skipAmbiguous] != 1 {
		t.Fatalf("binds = %v skipped = %v, want an ambiguous skip", binds, got.Skipped)
	}
}

func TestBindsLiveWorkloadNeedsTheSyncingApplicationRepository(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		trackedPod(t, "w-api", "api", nil, nil),
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
	)
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 {
		t.Fatalf("binds = %v, want none for a workload no application syncs", binds)
	}
}
