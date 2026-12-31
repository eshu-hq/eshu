// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func TestBuildExcludesApplicationSetsAndUnrenderedTemplates(t *testing.T) {
	t.Parallel()

	concrete := argoAppInCluster(t, "hub-qa", "app-concrete", "argocd", "platform-ui",
		argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
			"destination_server": "https://kubernetes.default.svc", "destination_namespace": "ops",
			"project": "platform", "target_revision": "HEAD",
		})
	appset := argoAppInCluster(t, "hub-qa", "appset-addons", "argocd", "cluster-addons",
		"argoproj.io/v1alpha1/applicationsets", "https://github.com/acme/gitops-addons.git", map[string]any{
			"destination_server": "{{.server}}", "destination_namespace": "{{.namespace}}",
			"project": "addons", "target_revision": "main",
		})
	templatedApp := argoAppInCluster(t, "hub-qa", "app-template", "argocd", "{{.addon}}-{{.environment}}",
		argoApplicationsGVR, "{{.repoURL}}", map[string]any{
			"destination_server": "{{.server}}", "destination_namespace": "{{.namespace}}",
			"project": "{{.project}}", "target_revision": "{{.revision}}",
		})
	templatedDestOnly := argoAppInCluster(t, "hub-qa", "app-template-dest", "argocd", "addons-template",
		argoApplicationsGVR, "https://github.com/acme/gitops-addons.git", map[string]any{
			"destination_server": "https://{{.cluster}}.example.com",
		})
	whitespaceRepoWithTemplateSources := argoAppInCluster(t, "hub-qa", "app-ws-template", "argocd", "ws-template",
		argoApplicationsGVR, "   ", map[string]any{
			"sources": []any{map[string]any{"repo_url": "https://github.com/acme/{{env}}.git"}},
		})
	concreteMultiSourceWithExtraTemplate := argoAppInCluster(t, "hub-qa", "app-multi-concrete", "argocd", "billing-spoke-b-qa",
		argoApplicationsGVR, "https://github.com/acme/values.git", map[string]any{
			"destination_server": "https://2222.gr7.us-east-1.eks.amazonaws.com",
			"sources": []any{
				map[string]any{"repo_url": "https://github.com/acme/charts.git"},
				map[string]any{"repo_url": "https://github.com/acme/{{env}}.git"},
			},
		})

	snap := build(t, concrete, appset, templatedApp, templatedDestOnly, whitespaceRepoWithTemplateSources, concreteMultiSourceWithExtraTemplate)
	rows := snap.Nodes[gitOpsApplicationLabel]
	if len(rows) != 2 {
		t.Fatalf("KubernetesGitOpsApplication rows = %d (%v), want 2 concrete Applications only", len(rows), rows)
	}
	gotUIDs := []string{rowString(rows[0], "uid"), rowString(rows[1], "uid")}
	if gotUIDs[0] != "app-concrete" || gotUIDs[1] != "app-multi-concrete" {
		t.Fatalf("materialized uids = %v, want [app-concrete app-multi-concrete]", gotUIDs)
	}
	if len(snap.Bridge.ArgoApps) != 2 {
		t.Fatalf("Bridge.ArgoApps = %+v, want 2 concrete ArgoApps", snap.Bridge.ArgoApps)
	}

	// Duplicate observation order invariance: transitioning from concrete
	// Application to ApplicationSet excludes it regardless of load order.
	olderConcrete := argoAppInCluster(t, "hub-qa", "app-flip", "argocd", "flip",
		argoApplicationsGVR, "https://github.com/acme/repo.git", nil)
	newerAppset := newerAs(argoAppInCluster(t, "hub-qa", "app-flip", "argocd", "flip",
		"argoproj.io/v1alpha1/applicationsets", "https://github.com/acme/repo.git", nil))
	for name, order := range map[string][]facts.Envelope{
		"older-then-newer": {olderConcrete, newerAppset},
		"newer-then-older": {newerAppset, olderConcrete},
	} {
		s := build(t, order...)
		if len(s.Nodes[gitOpsApplicationLabel]) != 0 || len(s.Bridge.ArgoApps) != 0 {
			t.Fatalf("%s: expected excluded node and argo app, got nodes=%v argo=%v",
				name, s.Nodes[gitOpsApplicationLabel], s.Bridge.ArgoApps)
		}
	}
}

func TestArgoSyncsSplitHubClusterAffinityAndMismatchRejection(t *testing.T) {
	t.Parallel()

	t.Run("spoke-b-qa workload never matches *-spoke-a-dev app on external URL while valid split-hub syncs bind", func(t *testing.T) {
		hubApps := []facts.Envelope{
			// hub-qa manages spoke-a-dev apps (external URL, no destination_cluster_id).
			argoAppInCluster(t, "hub-qa", "app-payments-spoke-a-dev", "argocd", "payments-spoke-a-dev",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				}),
			// hub-prod manages spoke-b-qa apps (external URL, no destination_cluster_id).
			argoAppInCluster(t, "hub-prod", "app-payments-spoke-b-qa", "argocd", "payments-spoke-b-qa",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				}),
			// Split-hub same app name "api-svc" differentiated by destination_name.
			argoAppInCluster(t, "hub-qa", "app-api-svc-dev", "argocd", "api-svc",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-a-dev",
				}),
			argoAppInCluster(t, "hub-prod", "app-api-svc-qa", "argocd", "api-svc",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-b-qa",
				}),
			// Same spoke-a-dev server URL with no cluster suffix or destination_name:
			// inferred server-to-cluster affinity pins 11111 -> spoke-a-dev.
			argoAppInCluster(t, "hub-qa", "app-shared-dev-only", "argocd", "shared-svc",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				}),
		}

		spokeBSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "rs-stale-dev-ref", "payments-5f9c",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments-spoke-a-dev:apps/ReplicaSet:payments/payments-5f9c"}, nil),
			trackedPodInCluster(t, "spoke-b-qa", "dep-payments-qa", "payments",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments-spoke-b-qa:apps/Deployment:payments/payments"}, nil),
			trackedPodInCluster(t, "spoke-b-qa", "dep-api-svc", "api-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "api-svc:apps/Deployment:payments/api-svc"}, nil),
			trackedPodInCluster(t, "spoke-b-qa", "dep-shared-qa", "shared-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "shared-svc:apps/Deployment:payments/shared-svc"}, nil),
		)
		gotQA := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeBSnap)
		assertBridges(t, gotQA,
			wantBridge{relSyncsResource, "app-api-svc-qa", "dep-api-svc", resolutionArgoTracking},
			wantBridge{relSyncsResource, "app-payments-spoke-b-qa", "dep-payments-qa", resolutionArgoTrackingCrossCluster},
		)
		if gotQA.Skipped[skipUnresolved] != 2 {
			t.Fatalf("spoke-b-qa skipped = %v, want 2 unresolved", gotQA.Skipped)
		}

		spokeASnap := build(t,
			trackedPodInCluster(t, "spoke-a-dev", "dep-payments-dev", "payments",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments-spoke-a-dev:apps/Deployment:payments/payments"}, nil),
			trackedPodInCluster(t, "spoke-a-dev", "dep-api-svc-dev", "api-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "api-svc:apps/Deployment:payments/api-svc"}, nil),
			trackedPodInCluster(t, "spoke-a-dev", "dep-shared-dev", "shared-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "shared-svc:apps/Deployment:payments/shared-svc"}, nil),
		)
		gotDev := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeASnap)
		assertBridges(t, gotDev,
			wantBridge{relSyncsResource, "app-api-svc-dev", "dep-api-svc-dev", resolutionArgoTracking},
			wantBridge{relSyncsResource, "app-payments-spoke-a-dev", "dep-payments-dev", resolutionArgoTrackingCrossCluster},
			wantBridge{relSyncsResource, "app-shared-dev-only", "dep-shared-dev", resolutionArgoTrackingCrossCluster},
		)
	})
}

func TestBindsLiveWorkloadClusterEnvDisambiguationFiveInstances(t *testing.T) {
	t.Parallel()

	// platform-ui has 5 WorkloadInstance nodes across spoke-a-dev, spoke-b-qa,
	// spoke-c-stage, spoke-d-prod, hub-qa, and NO namespace environment label.
	fiveInstances := []WorkloadInstanceCandidate{
		{RepoID: "repo-platform-ui", InstanceID: "wi-pui-spoke-a-dev", Name: "platform-ui", Environment: "spoke-a-dev", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-platform-ui", InstanceID: "wi-pui-spoke-b-qa", Name: "platform-ui", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-platform-ui", InstanceID: "wi-pui-spoke-c-stage", Name: "platform-ui", Environment: "spoke-c-stage", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-platform-ui", InstanceID: "wi-pui-spoke-d-prod", Name: "platform-ui", Environment: "spoke-d-prod", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-platform-ui", InstanceID: "wi-pui-hub-qa", Name: "platform-ui", Environment: "hub-qa", Via: WorkloadInstanceViaRepoID},
	}

	for _, tc := range []struct {
		clusterID  string
		wantTarget string
	}{
		{"hub-qa", "wi-pui-hub-qa"},
		{"spoke-b-qa", "wi-pui-spoke-b-qa"},
		{"spoke-a-dev", "wi-pui-spoke-a-dev"},
	} {
		t.Run(tc.clusterID, func(t *testing.T) {
			snap := build(t,
				argoAppInCluster(t, tc.clusterID, "app-pui", "argocd", "platform-ui",
					argoApplicationsGVR, "https://github.com/acme/platform-ui.git", map[string]any{
						"destination_server": "https://kubernetes.default.svc",
					}),
				trackedPodInCluster(t, tc.clusterID, "w-pui", "platform-ui",
					map[string]any{"argocd.argoproj.io/tracking-id": "platform-ui:apps/Deployment:ops/platform-ui"}, nil),
				envelope(t, cloud.KubernetesNamespaceFactKind, "f-ns-ops", map[string]any{
					"object_id": "ns-ops", "cluster_id": tc.clusterID, "namespace": "ops",
					"labels": map[string]any{"kubernetes.io/metadata.name": "ops"},
				}),
			)
			got := resolve(t, &fakeLookup{
				repos:     []facts.Envelope{repoFact("repo-platform-ui", "https://github.com/acme/platform-ui")},
				instances: fiveInstances,
			}, snap)
			binds := bindRows(got)
			if len(binds) != 1 || rowString(binds[0], "target_key") != tc.wantTarget {
				t.Fatalf("cluster %s binds = %v, want single bind to %s", tc.clusterID, binds, tc.wantTarget)
			}
		})
	}
}

func TestBindsLiveWorkloadMultiClusterPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	hubApps := []facts.Envelope{
		argoAppInCluster(t, "hub-qa", "app-pui-hub-qa", "argocd", "platform-ui",
			argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
				"destination_server": "https://kubernetes.default.svc",
				"sources": []any{
					map[string]any{"repo_url": "https://github.com/acme/gitops-config.git"},
					map[string]any{"repo_url": "https://github.com/acme/helm-charts.git"},
				},
			}),
		argoAppInCluster(t, "hub-qa", "app-billing-spoke-a-dev", "argocd", "billing-api-spoke-a-dev",
			argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
				"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-a-dev",
				"sources": []any{
					map[string]any{"repo_url": "https://github.com/acme/gitops-config.git"},
					map[string]any{"repo_url": "https://github.com/acme/helm-charts.git"},
				},
			}),
		argoAppInCluster(t, "hub-prod", "app-billing-spoke-b-qa", "argocd", "billing-api-spoke-b-qa",
			argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa",
				"sources": []any{
					map[string]any{"repo_url": "https://github.com/acme/gitops-config.git"},
					map[string]any{"repo_url": "https://github.com/acme/helm-charts.git"},
				},
			}),
		argoAppInCluster(t, "hub-prod", "app-checkout-spoke-b-qa", "argocd", "checkout-spoke-b-qa",
			argoApplicationsGVR, "https://github.com/acme/checkout.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa",
			}),
		argoAppInCluster(t, "hub-prod", "app-addons-spoke-b-qa", "argocd", "cluster-addons-spoke-b-qa",
			argoApplicationsGVR, "https://github.com/acme/gitops-addons.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa",
			}),
		argoAppInCluster(t, "hub-prod", "app-worker-spoke-b-qa", "argocd", "worker-spoke-b-qa",
			argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa",
			}),
	}

	repos := []facts.Envelope{
		repoFact("repo-gitops-config", "https://github.com/acme/gitops-config"),
		repoFact("repo-helm-charts", "https://github.com/acme/helm-charts"),
		repoFact("repo-gitops-addons", "https://github.com/acme/gitops-addons"),
		repoFact("repo-checkout", "https://github.com/acme/checkout"),
		repoFact("repo-billing-api", "https://github.com/acme/billing-api"),
	}

	instances := []WorkloadInstanceCandidate{
		{RepoID: "repo-gitops-config", InstanceID: "wi-pui-hub-qa", Name: "platform-ui", Environment: "hub-qa", Via: WorkloadInstanceViaDeploymentSource},
		{RepoID: "repo-gitops-config", InstanceID: "wi-pui-spoke-b-qa", Name: "platform-ui", Environment: "spoke-b-qa", Via: WorkloadInstanceViaDeploymentSource},
		{RepoID: "repo-billing-api", InstanceID: "wi-billing-spoke-a-dev", Name: "billing-api", Environment: "spoke-a-dev", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-billing-api", InstanceID: "wi-billing-spoke-b-qa", Name: "billing-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-checkout", InstanceID: "wi-checkout-dev", Name: "checkout", Environment: "dev", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-checkout", InstanceID: "wi-checkout-qa", Name: "checkout", Environment: "qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-checkout", InstanceID: "wi-checkout-hub-qa", Name: "checkout", Environment: "hub-qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-gitops-addons", InstanceID: "wi-addons-spoke-b-qa", Name: "gitops-addons", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-team-a", InstanceID: "wi-worker-a-spoke-b-qa", Name: "worker", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		{RepoID: "repo-team-b", InstanceID: "wi-worker-b-spoke-b-qa", Name: "worker", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
	}

	// 1. Hub cluster (hub-qa): local app emits DEPLOYS_FROM + SYNCS_RESOURCE + BINDS_LIVE_WORKLOAD.
	hubSnap := build(t,
		hubApps[0],
		trackedPodInCluster(t, "hub-qa", "w-pui-hub", "platform-ui",
			map[string]any{"argocd.argoproj.io/tracking-id": "platform-ui:apps/Deployment:ops/platform-ui"}, nil),
	)
	gotHub := resolve(t, &fakeLookup{gitopsApps: hubApps, repos: repos, instances: instances}, hubSnap)
	assertBridges(t, gotHub,
		wantBridge{relBindsLiveWorkload, "w-pui-hub", "wi-pui-hub-qa", resolutionDeployRepoWorkload + resolutionEnvClusterSuffix},
		wantBridge{relDeploysFrom, "app-pui-hub-qa", "repo-gitops-config", resolutionGitOpsRepoURL},
		wantBridge{relDeploysFrom, "app-pui-hub-qa", "repo-helm-charts", resolutionGitOpsRepoURL},
		wantBridge{relSyncsResource, "app-pui-hub-qa", "w-pui-hub", resolutionArgoTracking},
	)

	// 2. Spoke A (spoke-a-dev): billing-api binds via env fallback when repo pool has zero billing-api candidates.
	spokeASnap := build(t,
		trackedPodInCluster(t, "spoke-a-dev", "w-billing-dev", "billing-api",
			map[string]any{"argocd.argoproj.io/tracking-id": "billing-api-spoke-a-dev:apps/Deployment:billing/billing-api"}, nil),
	)
	gotSpokeA := resolve(t, &fakeLookup{gitopsApps: hubApps, repos: repos, instances: instances}, spokeASnap)
	assertBridges(t, gotSpokeA,
		wantBridge{relBindsLiveWorkload, "w-billing-dev", "wi-billing-spoke-a-dev", resolutionWorkloadNameEnv},
		wantBridge{relSyncsResource, "app-billing-spoke-a-dev", "w-billing-dev", resolutionArgoTracking},
	)

	// 3. Spoke B (spoke-b-qa): billing-api binds via fallback, checkout binds by canonical env token,
	// third-party addons stay unresolved, and ambiguous worker fails closed.
	spokeBSnap := build(t,
		trackedPodInCluster(t, "spoke-b-qa", "w-billing-qa", "billing-api",
			map[string]any{"argocd.argoproj.io/tracking-id": "billing-api-spoke-b-qa:apps/Deployment:billing/billing-api"}, nil),
		trackedPodInCluster(t, "spoke-b-qa", "w-checkout-qa", "checkout",
			map[string]any{"argocd.argoproj.io/tracking-id": "checkout-spoke-b-qa:apps/Deployment:checkout/checkout"}, nil),
		trackedPodInCluster(t, "spoke-b-qa", "w-cert-manager", "cert-manager",
			map[string]any{"argocd.argoproj.io/tracking-id": "cluster-addons-spoke-b-qa:apps/Deployment:cert-manager/cert-manager"}, nil),
		trackedPodInCluster(t, "spoke-b-qa", "w-karpenter", "karpenter",
			map[string]any{"argocd.argoproj.io/tracking-id": "cluster-addons-spoke-b-qa:apps/Deployment:karpenter/karpenter"}, nil),
		trackedPodInCluster(t, "spoke-b-qa", "w-worker-qa", "worker",
			map[string]any{"argocd.argoproj.io/tracking-id": "worker-spoke-b-qa:apps/Deployment:jobs/worker"}, nil),
	)
	gotSpokeB := resolve(t, &fakeLookup{gitopsApps: hubApps, repos: repos, instances: instances}, spokeBSnap)
	assertBridges(t, gotSpokeB,
		wantBridge{relBindsLiveWorkload, "w-billing-qa", "wi-billing-spoke-b-qa", resolutionWorkloadNameEnv},
		wantBridge{relBindsLiveWorkload, "w-checkout-qa", "wi-checkout-qa", resolutionRepoWorkloadName + resolutionEnvClusterSuffix},
		wantBridge{relSyncsResource, "app-addons-spoke-b-qa", "w-cert-manager", resolutionArgoTracking},
		wantBridge{relSyncsResource, "app-addons-spoke-b-qa", "w-karpenter", resolutionArgoTracking},
		wantBridge{relSyncsResource, "app-billing-spoke-b-qa", "w-billing-qa", resolutionArgoTracking},
		wantBridge{relSyncsResource, "app-checkout-spoke-b-qa", "w-checkout-qa", resolutionArgoTracking},
		wantBridge{relSyncsResource, "app-worker-spoke-b-qa", "w-worker-qa", resolutionArgoTracking},
	)
	if gotSpokeB.Skipped[skipUnresolved] != 2 || gotSpokeB.Skipped[skipAmbiguous] != 1 {
		t.Fatalf("spoke-b-qa skipped = %v, want 2 unresolved and 1 ambiguous", gotSpokeB.Skipped)
	}
}

func TestBindsLiveWorkloadFallbackNeverLeaksAcrossReposAndFailsClosedOnAmbiguity(t *testing.T) {
	t.Parallel()

	t.Run("repo-a owns billing-api in spoke-a-dev so spoke-b-qa workload never binds unrelated repo-b", func(t *testing.T) {
		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-prod", "app-repo-a-qa", "argocd", "billing-a-qa",
				argoApplicationsGVR, "https://github.com/acme/repo-a.git", map[string]any{
					"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-b-qa",
				}),
		}
		repos := []facts.Envelope{
			repoFact("repo-a", "https://github.com/acme/repo-a"),
			repoFact("repo-b", "https://github.com/acme/repo-b"),
		}
		instances := []WorkloadInstanceCandidate{
			{RepoID: "repo-a", InstanceID: "wi-a-dev", Name: "billing-api", Environment: "spoke-a-dev", Via: WorkloadInstanceViaRepoID},
			{RepoID: "repo-b", InstanceID: "wi-b-qa", Name: "billing-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		}
		snap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-billing-a-qa", "billing-api",
				map[string]any{"argocd.argoproj.io/tracking-id": "billing-a-qa:apps/Deployment:billing/billing-api"}, nil),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps, repos: repos, instances: instances}, snap)
		assertBridges(t, got,
			wantBridge{relSyncsResource, "app-repo-a-qa", "w-billing-a-qa", resolutionArgoTracking},
		)
		if got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("skipped = %v, want 1 unresolved (must not cross-bind repo-b's WorkloadInstance)", got.Skipped)
		}
	})

	t.Run("gitops-addons workload matching two distinct repos in same env fails closed as ambiguous", func(t *testing.T) {
		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-prod", "app-addons-qa", "argocd", "addons-spoke-b-qa",
				argoApplicationsGVR, "https://github.com/acme/gitops-addons.git", map[string]any{
					"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-b-qa",
				}),
		}
		repos := []facts.Envelope{
			repoFact("repo-gitops-addons", "https://github.com/acme/gitops-addons"),
		}
		instances := []WorkloadInstanceCandidate{
			{RepoID: "repo-team-a", InstanceID: "wi-proxy-a-qa", Name: "edge-proxy", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
			{RepoID: "repo-team-b", InstanceID: "wi-proxy-b-qa", Name: "edge-proxy", Environment: "spoke-b-qa", Via: WorkloadInstanceViaRepoID},
		}
		snap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-edge-proxy-qa", "edge-proxy",
				map[string]any{"argocd.argoproj.io/tracking-id": "addons-spoke-b-qa:apps/Deployment:edge/edge-proxy"}, nil),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps, repos: repos, instances: instances}, snap)
		assertBridges(t, got,
			wantBridge{relSyncsResource, "app-addons-qa", "w-edge-proxy-qa", resolutionArgoTracking},
		)
		if got.Skipped[skipAmbiguous] != 1 {
			t.Fatalf("skipped = %v, want 1 ambiguous", got.Skipped)
		}
	})
}

type absentRetractingWriter struct {
	recordingWriter
	absentKeep map[string][]string
}

func (w *absentRetractingWriter) RetractAbsentKubernetesTopologyNodesInLabel(
	_ context.Context,
	_, label string,
	keepUIDs []string,
	_ string,
) error {
	w.calls = append(w.calls, "retract-absent:"+label)
	if w.absentKeep == nil {
		w.absentKeep = map[string][]string{}
	}
	w.absentKeep[label] = slices.Clone(keepUIDs)
	return nil
}

func TestHandlerRetractsExcludedApplicationSetsAndStaleAppsEvenWithUnrelatedQuarantine(t *testing.T) {
	t.Parallel()

	concrete := argoAppInCluster(t, "hub-qa", "app-live", "argocd", "platform-ui",
		argoApplicationsGVR, "https://github.com/acme/gitops-config.git", nil)
	appset := argoAppInCluster(t, "hub-qa", "appset-template", "argocd", "{{.addon}}-{{.environment}}",
		"argoproj.io/v1alpha1/applicationsets", "{{.repoURL}}", nil)
	badPlatform := envelope(t, cloud.KubernetesPlatformResourceFactKind, "f-bad-platform", map[string]any{
		"object_id": "bad-pr", "cluster_id": "hub-qa", "family": "crossplane",
		"group_version_resource": "invalid-gvr", "kind": "Bad",
	})
	badGitOps := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-bad-gitops", map[string]any{
		"cluster_id": "hub-qa", "name": "missing-object-id",
	})

	t.Run("complete snapshot supersedes stale-node retract with 9 absent-node calls", func(t *testing.T) {
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, appset}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if slices.Contains(w.calls, "retract-nodes:hub-qa") {
			t.Fatalf("complete snapshot with AbsentNodeRetractor must not run redundant RetractStaleKubernetesTopologyNodes; calls=%v", w.calls)
		}
		if gotKeep, called := w.absentKeep[gitOpsApplicationLabel]; !called || !slices.Equal(gotKeep, []string{"app-live"}) {
			t.Fatalf("gitops absent retract = (%v, %v), want (true, [app-live])", called, gotKeep)
		}
		if len(w.absentKeep) != len(nodeLabels) {
			t.Fatalf("swept labels = %d, want %d", len(w.absentKeep), len(nodeLabels))
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=complete") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=complete", res.EvidenceSummary)
		}
	})

	t.Run("quarantined platform_resource reports per_label reconciliation and exact swept vs blocked labels", func(t *testing.T) {
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, appset, badPlatform}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if _, crossplaneRetracted := w.absentKeep[crossplaneResourceLabel]; crossplaneRetracted {
			t.Fatalf("quarantined platform_resource must protect %s from absent retract", crossplaneResourceLabel)
		}
		if len(w.absentKeep) != len(nodeLabels)-1 {
			t.Fatalf("swept labels = %d, want %d (all labels except %s)", len(w.absentKeep), len(nodeLabels)-1, crossplaneResourceLabel)
		}
		if gotKeep, ok := w.absentKeep[gitOpsApplicationLabel]; !ok || !slices.Equal(gotKeep, []string{"app-live"}) {
			t.Fatalf("gitops absent retract = (%v, %v), want (true, [app-live])", ok, gotKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=per_label") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_labels=[KubernetesExternalSecret,KubernetesGatewayRoute,KubernetesGitOpsApplication,KubernetesIngress,KubernetesNode,KubernetesPVC,KubernetesSecret,KubernetesService]") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[KubernetesCrossplaneResource]") {
			t.Fatalf("EvidenceSummary = %q, want per_label reconciliation, 8 swept labels, and blocked Crossplane label", res.EvidenceSummary)
		}
	})

	t.Run("quarantined gitops_application protects GitOps apps from absent retract", func(t *testing.T) {
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, badGitOps}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if _, gitopsRetracted := w.absentKeep[gitOpsApplicationLabel]; gitopsRetracted {
			t.Fatalf("quarantined gitops_application must protect %s from absent retract", gitOpsApplicationLabel)
		}
		if len(w.absentKeep) != len(nodeLabels)-1 {
			t.Fatalf("swept labels = %d, want %d (all labels except %s)", len(w.absentKeep), len(nodeLabels)-1, gitOpsApplicationLabel)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=per_label") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[KubernetesGitOpsApplication]") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=per_label and blocked GitOps label", res.EvidenceSummary)
		}
	})

	t.Run("partial snapshot never runs absent node retract", func(t *testing.T) {
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(nil))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("partial snapshot ran absent node retract: %v", w.absentKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source", res.EvidenceSummary)
		}
	})
}

func TestBindsLiveWorkloadSpokeWithoutHubApplicationPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	instances := []WorkloadInstanceCandidate{
		{RepoID: "repo-billing-api", InstanceID: "wi-billing-spoke-b-qa", Name: "billing-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-billing-api", InstanceID: "wi-billing-spoke-a-dev", Name: "billing-api", Environment: "spoke-a-dev", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-orders-api", InstanceID: "wi-orders-qa", Name: "orders-api", Environment: "qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-catalog-api", InstanceID: "wi-catalog-spoke-b-qa", Name: "catalog-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-payments-api", InstanceID: "wi-payments-spoke-b-qa", Name: "payments-api", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-team-a", InstanceID: "wi-worker-a-qa", Name: "worker", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-team-b", InstanceID: "wi-worker-b-qa", Name: "worker", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
		{RepoID: "repo-ext-only", InstanceID: "wi-ext-chart-qa", Name: "ext-service", Environment: "spoke-b-qa", Via: WorkloadInstanceViaEnvironmentName},
	}

	t.Run("tracked spoke workload binds and derives ownership when hub ArgoCD app is absent while negative and ambiguous fail closed", func(t *testing.T) {
		spokeSnap := build(t,
			// Positive: tracking annotation present, hub app absent, exact cluster WorkloadInstance exists.
			trackedPodInCluster(t, "spoke-b-qa", "w-billing-qa", "billing-api",
				map[string]any{"argocd.argoproj.io/tracking-id": "billing-api-spoke-b-qa:apps/Deployment:api/billing-api"}, nil),
			// Positive: instance label only, exact cluster WorkloadInstance exists.
			trackedPodInCluster(t, "spoke-b-qa", "w-catalog-inst", "catalog-api",
				nil, map[string]any{"app.kubernetes.io/instance": "catalog-api"}),
			// Negative: instance label only with only canonical-tier ("qa") instance (not exact cluster) must fail closed.
			trackedPodInCluster(t, "spoke-b-qa", "w-orders-inst-tier-only", "orders-api",
				nil, map[string]any{"app.kubernetes.io/instance": "orders-api"}),
			// Negative: stale cross-env tracking ref (spoke-a-dev on spoke-b-qa) must never bind.
			trackedPodInCluster(t, "spoke-b-qa", "w-stale-dev-ref", "payments-api",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments-spoke-a-dev:apps/Deployment:api/payments-api"}, nil),
			// Negative: untracked workload (no tracking annotation or instance label) never binds.
			trackedPodInCluster(t, "spoke-b-qa", "w-untracked", "billing-api", nil, nil),
			// Ambiguous: two distinct WorkloadInstances in spoke-b-qa for "worker" fail closed.
			trackedPodInCluster(t, "spoke-b-qa", "w-ambiguous-worker", "worker",
				map[string]any{"argocd.argoproj.io/tracking-id": "worker-spoke-b-qa:apps/Deployment:jobs/worker"}, nil),
		)
		got := resolve(t, &fakeLookup{instances: instances}, spokeSnap)
		assertBridges(t, got,
			wantBridge{relBindsLiveWorkload, "w-billing-qa", "wi-billing-spoke-b-qa", resolutionWorkloadNameEnv},
			wantBridge{relBindsLiveWorkload, "w-catalog-inst", "wi-catalog-spoke-b-qa", resolutionWorkloadNameEnv},
		)
		assertOwnership(t, got, []k8sstore.OwnershipRow{
			ownershipRow("spoke-b-qa", "w-billing-qa", "repo-billing-api", OwnershipSourceBindsLiveWorkload, ""),
			ownershipRow("spoke-b-qa", "w-catalog-inst", "repo-catalog-api", OwnershipSourceBindsLiveWorkload, ""),
		})
	})

	t.Run("synced workload with un-ingested external chart repo binds via fallback and derives ownership", func(t *testing.T) {
		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-prod", "app-ext-chart", "argocd", "ext-service-spoke-b-qa", argoApplicationsGVR,
				"https://charts.external.example.com/helm", map[string]any{
					"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-b-qa",
				}),
		}
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-ext-svc", "ext-service",
				map[string]any{"argocd.argoproj.io/tracking-id": "ext-service-spoke-b-qa:apps/Deployment:api/ext-service"}, nil),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps, instances: instances}, spokeSnap)
		assertBridges(t, got,
			wantBridge{relBindsLiveWorkload, "w-ext-svc", "wi-ext-chart-qa", resolutionWorkloadNameEnv},
			wantBridge{relSyncsResource, "app-ext-chart", "w-ext-svc", resolutionArgoTracking},
		)
		assertOwnership(t, got, []k8sstore.OwnershipRow{
			ownershipRow("spoke-b-qa", "w-ext-svc", "repo-ext-only", OwnershipSourceBindsLiveWorkload, "app-ext-chart"),
		})
	})

	t.Run("ambiguous ArgoCD sync never bypasses ambiguity via unsynced fallback", func(t *testing.T) {
		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-1", "app-dup-1", "argocd", "billing-api-spoke-b-qa", argoApplicationsGVR, "", map[string]any{
				"destination_cluster_id": "spoke-b-qa",
			}),
			argoAppInCluster(t, "hub-2", "app-dup-2", "argocd", "billing-api-spoke-b-qa", argoApplicationsGVR, "", map[string]any{
				"destination_cluster_id": "spoke-b-qa",
			}),
		}
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-billing-amb", "billing-api",
				map[string]any{"argocd.argoproj.io/tracking-id": "billing-api-spoke-b-qa:apps/Deployment:api/billing-api"}, nil),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps, instances: instances}, spokeSnap)
		if len(got.Rows) != 0 || len(got.Ownership) != 0 || got.Skipped[skipAmbiguous] != 1 {
			t.Fatalf("rows=%v ownership=%v skipped=%v, want 0 rows, 0 ownership, 1 ambiguous", got.Rows, got.Ownership, got.Skipped)
		}
	})

	t.Run("unpinned opaque external ArgoCD app never bypasses fail-closed sync via unsynced fallback", func(t *testing.T) {
		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-1", "app-opaque", "argocd", "catalog-api", argoApplicationsGVR, "https://github.com/org/unrelated.git", map[string]any{
				"destination_server": "https://99999.gr7.us-east-1.eks.amazonaws.com",
			}),
		}
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-opaque", "catalog-api",
				nil, map[string]any{"app.kubernetes.io/instance": "catalog-api"}),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps, instances: instances}, spokeSnap)
		if len(got.Rows) != 0 || len(got.Ownership) != 0 || got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("rows=%v ownership=%v skipped=%v, want 0 rows, 0 ownership, 1 unresolved", got.Rows, got.Ownership, got.Skipped)
		}
	})
}
