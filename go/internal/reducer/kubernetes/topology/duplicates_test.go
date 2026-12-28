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

// newerAs returns env re-observed one minute later under a new fact id.
func newerAs(env facts.Envelope) facts.Envelope {
	env.FactID += "-newer"
	env.ObservedAt = env.ObservedAt.Add(time.Minute)
	return env
}

// buildBothOrders builds envs forward and reversed, requires identical
// snapshots, and returns the forward one.
func buildBothOrders(t *testing.T, envs ...facts.Envelope) Snapshot {
	t.Helper()
	forward := build(t, envs...)
	reversed := make([]facts.Envelope, 0, len(envs))
	for i := len(envs) - 1; i >= 0; i-- {
		reversed = append(reversed, envs[i])
	}
	backward := build(t, reversed...)
	if got, want := fmt.Sprintf("%v", backward), fmt.Sprintf("%v", forward); got != want {
		t.Fatalf("reverse-order build differs:\n got %s\nwant %s", got, want)
	}
	return forward
}

// TestBuildDuplicateFactsResolveByObservationNotLoadOrder proves every
// per-object map follows the same latest-observation winner as the node row:
// a newer fact that drops a reference removes the stale edge input, and an
// older fact loaded last never overwrites the newer one (#12231).
func TestBuildDuplicateFactsResolveByObservationNotLoadOrder(t *testing.T) {
	t.Parallel()
	svc := kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil)
	cases := []struct {
		name  string
		envs  func() []facts.Envelope
		check func(t *testing.T, s Snapshot)
	}{{
		name: "ingress backend dropped",
		envs: func() []facts.Envelope {
			older := kindFact(t, cloud.KubernetesIngressFactKind, "ing", "web", map[string]any{
				"paths": []any{map[string]any{"backend_service": "api"}},
			})
			newer := newerAs(kindFact(t, cloud.KubernetesIngressFactKind, "ing", "web", nil))
			return []facts.Envelope{svc, older, newer}
		},
		check: func(t *testing.T, s Snapshot) { requireNoEdge(t, s, "ROUTES_TO_SERVICE ing->svc") },
	}, {
		name: "route backend dropped",
		envs: func() []facts.Envelope {
			older := kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
				"route_kind": "HTTPRoute", "backend_refs": []any{map[string]any{"name": "api"}},
			})
			newer := newerAs(kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
				"route_kind": "HTTPRoute",
			}))
			return []facts.Envelope{svc, older, newer}
		},
		check: func(t *testing.T, s Snapshot) { requireNoEdge(t, s, "ROUTES_TO_SERVICE route->svc") },
	}, {
		name: "external secret target cleared",
		envs: func() []facts.Envelope {
			older := kindFact(t, cloud.KubernetesExternalSecretFactKind, "es", "sync", map[string]any{
				"source_kind": "ExternalSecret", "target_secret_name": "synced",
			})
			newer := newerAs(kindFact(t, cloud.KubernetesExternalSecretFactKind, "es", "sync", map[string]any{
				"source_kind": "ExternalSecret",
			}))
			return []facts.Envelope{secret(t, "s-target", "synced"), older, newer}
		},
		check: func(t *testing.T, s Snapshot) { requireNoEdge(t, s, "MATERIALIZES_SECRET es->s-target") },
	}, {
		name: "gitops application stops being an argo application",
		envs: func() []facts.Envelope {
			tracked := pod(t, "deploy", "api", map[string]any{
				"annotations": map[string]any{"argocd.argoproj.io/tracking-id": "payments-api:apps/Deployment:payments/api"},
			})
			older := kindFact(t, cloud.KubernetesGitOpsApplicationFactKind, "app", "payments-api", map[string]any{
				"group_version_resource": argoApplicationsGVR, "controller_kind": "argocd",
			})
			newer := newerAs(kindFact(t, cloud.KubernetesGitOpsApplicationFactKind, "app", "payments-api", map[string]any{
				"group_version_resource": "kustomize.toolkit.fluxcd.io/v1/kustomizations", "controller_kind": "flux",
			}))
			return []facts.Envelope{tracked, older, newer}
		},
		check: func(t *testing.T, s Snapshot) {
			if len(s.Bridge.ArgoApps) != 0 {
				t.Fatalf("Bridge.ArgoApps = %+v, want empty when newer observation is Flux", s.Bridge.ArgoApps)
			}
			got := resolve(t, &fakeLookup{}, s)
			for _, row := range got.Rows {
				if rowString(row, "relationship_type") == relSyncsResource {
					t.Fatalf("unexpected SYNCS_RESOURCE bridge %v after app became Flux", row)
				}
			}
		},
	}, {
		name: "pod template moved off a node",
		envs: func() []facts.Envelope {
			older := pod(t, "pod", "api-1", map[string]any{"node_name": "node-a"})
			newer := newerAs(pod(t, "pod", "api-1", nil))
			node := envelope(t, cloud.KubernetesNodeFactKind, "f-node", map[string]any{"object_id": "node", "cluster_id": "c1", "name": "node-a"})
			return []facts.Envelope{node, older, newer}
		},
		check: func(t *testing.T, s Snapshot) { requireNoEdge(t, s, "SCHEDULED_ON pod->node") },
	}, {
		name: "namespace environment label removed",
		envs: func() []facts.Envelope {
			older := namespaceFact(t, "payments", map[string]any{"environment": "prod"})
			newer := newerAs(namespaceFact(t, "payments", map[string]any{"team": "payments"}))
			return []facts.Envelope{older, newer}
		},
		check: func(t *testing.T, s Snapshot) {
			if len(s.Bridge.NamespaceEnvironments) != 0 {
				t.Fatalf("namespace environments = %v, want the newer unbound observation", s.Bridge.NamespaceEnvironments)
			}
		},
	}, {
		name: "persistent volume re-observed under one object id",
		envs: func() []facts.Envelope {
			claim := kindFact(t, cloud.KubernetesPersistentVolumeClaimFactKind, "pvc", "data", map[string]any{"volume_name": "pv-1"})
			pv := func(handle string) facts.Envelope {
				return envelope(t, cloud.KubernetesPersistentVolumeFactKind, "f-pv", map[string]any{
					"object_id": "pv", "cluster_id": "c1", "name": "pv-1", "csi_driver": ebsCSIDriver, "csi_volume_handle": handle,
				})
			}
			return []facts.Envelope{claim, pv("vol-old"), newerAs(pv("vol-new"))}
		},
		check: func(t *testing.T, s Snapshot) {
			if got := s.Nodes[pvcLabel][0]["csi_volume_handle"]; got != "vol-new" {
				t.Fatalf("csi_volume_handle = %v, want the newer observation of the one PV, not ambiguous", got)
			}
		},
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.check(t, buildBothOrders(t, tc.envs()...))
		})
	}
}

// TestBuildTwoPersistentVolumesSharingANameStayAmbiguous is the positive
// control for the PV dedupe: distinct object ids claiming one name are two
// volumes, so the claim keeps nil CSI fields in either load order.
func TestBuildTwoPersistentVolumesSharingANameStayAmbiguous(t *testing.T) {
	t.Parallel()
	pv := func(id, handle string) facts.Envelope {
		return envelope(t, cloud.KubernetesPersistentVolumeFactKind, "f-"+id, map[string]any{
			"object_id": id, "cluster_id": "c1", "name": "pv-1", "csi_driver": ebsCSIDriver, "csi_volume_handle": handle,
		})
	}
	s := buildBothOrders(t,
		kindFact(t, cloud.KubernetesPersistentVolumeClaimFactKind, "pvc", "data", map[string]any{"volume_name": "pv-1"}),
		pv("pv-a", "vol-a"), pv("pv-b", "vol-b"),
	)
	if got := s.Nodes[pvcLabel][0]["csi_volume_handle"]; got != nil {
		t.Fatalf("csi_volume_handle = %v, want nil for two volumes named pv-1", got)
	}
}
