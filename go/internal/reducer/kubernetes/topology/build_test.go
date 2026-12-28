// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

var testObserved = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func envelope(t *testing.T, kind, factID string, payload map[string]any) facts.Envelope {
	t.Helper()
	version, ok := cloud.KubernetesLiveSchemaVersion(kind)
	if !ok {
		t.Fatalf("no schema version for %s", kind)
	}
	return facts.Envelope{FactID: factID, FactKind: kind, SchemaVersion: version, ObservedAt: testObserved, Payload: payload}
}

// object builds a payload in cluster c1, namespace payments, named name.
func object(id, name string, extra map[string]any) map[string]any {
	p := map[string]any{"object_id": id, "cluster_id": "c1", "namespace": "payments", "name": name}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func rel(t *testing.T, id, kind, from, to string) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesRelationshipFactKind, id, map[string]any{
		"relationship_type": kind, "from_object_id": from, "to_object_id": to, "cluster_id": "c1",
	})
}

func pod(t *testing.T, id, name string, extra map[string]any) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesPodTemplateFactKind, "f-"+id, object(id, name, extra))
}

func kindFact(t *testing.T, kind, id, name string, extra map[string]any) facts.Envelope {
	t.Helper()
	return envelope(t, kind, "f-"+id, object(id, name, extra))
}

func secret(t *testing.T, id, name string) facts.Envelope {
	t.Helper()
	return kindFact(t, cloud.KubernetesSecretMetadataFactKind, id, name, map[string]any{"observation_source": "inferred_ref"})
}

func build(t *testing.T, envs ...facts.Envelope) Snapshot {
	t.Helper()
	snapshot, err := Build(envs)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	return snapshot
}

func edgeSet(snapshot Snapshot) map[string]string {
	out := map[string]string{}
	for _, edge := range snapshot.Edges {
		key := fmt.Sprintf("%s %s->%s", edge["relationship_type"], edge["source_uid"], edge["target_uid"])
		out[key], _ = edge["resolution_method"].(string)
	}
	return out
}

func requireEdge(t *testing.T, snapshot Snapshot, key, method string) {
	t.Helper()
	got, ok := edgeSet(snapshot)[key]
	if !ok {
		t.Fatalf("edge %q missing; edges = %v", key, edgeSet(snapshot))
	}
	if got != method {
		t.Fatalf("edge %q resolution_method = %q, want %q", key, got, method)
	}
}

func requireNoEdge(t *testing.T, snapshot Snapshot, key string) {
	t.Helper()
	if _, ok := edgeSet(snapshot)[key]; ok {
		t.Fatalf("edge %q must not be written; edges = %v", key, edgeSet(snapshot))
	}
}

func TestBuildResolvesEveryIntraClusterEdgeType(t *testing.T) {
	t.Parallel()
	snapshot := build(t, fullFixture(t)...)
	requireEdge(t, snapshot, "OWNS_WORKLOAD deploy->pod", resolutionOwnerReference)
	requireEdge(t, snapshot, "SELECTS_POD svc->pod", resolutionSelectorMatch)
	requireEdge(t, snapshot, "ROUTES_TO_SERVICE ing->svc", resolutionIngressBackend)
	requireEdge(t, snapshot, "ROUTES_TO_SERVICE route->svc", resolutionRouteBackendRef)
	requireEdge(t, snapshot, "SCHEDULED_ON pod->node", resolutionNodeName)
	requireEdge(t, snapshot, "MOUNTS_PVC pod->pvc", resolutionPVCRef)
	requireEdge(t, snapshot, "USES_SECRET_REF pod->s-db", resolutionSecretRef)
	requireEdge(t, snapshot, "USES_SECRET_REF ing->s-web", resolutionTLSSecret)
	requireEdge(t, snapshot, "USES_SECRET_REF route->s-gw", resolutionTLSSecret)
	requireEdge(t, snapshot, "MATERIALIZES_SECRET es->s-target", resolutionTargetSecret)
	requireNoEdge(t, snapshot, "SYNCS_RESOURCE app->deploy")
	if len(snapshot.Edges) != 10 {
		t.Fatalf("edge count = %d, want 10 (SYNCS_RESOURCE belongs to bridges): %v", len(snapshot.Edges), edgeSet(snapshot))
	}
	if _, ok := snapshot.Sources[gitOpsApplicationLabel]; ok {
		t.Fatalf("snapshot.Sources must not include %s after moving SYNCS_RESOURCE to bridges: %v", gitOpsApplicationLabel, snapshot.Sources)
	}
	if got := snapshot.Edges[0]["cluster_id"]; got != "c1" {
		t.Fatalf("edge cluster_id = %v, want c1", got)
	}
	if got := snapshot.Sources[workloadLabel]; len(got) != 2 {
		t.Fatalf("workload sources = %v, want deploy and pod", got)
	}
}

func TestBuildPrefersRelationshipFactOverNameReference(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil),
		kindFact(t, cloud.KubernetesIngressFactKind, "ing", "web", map[string]any{
			"paths": []any{map[string]any{"backend_service": "api"}},
		}),
		rel(t, "r1", "ingress_to_service", "ing", "svc"),
	)
	requireEdge(t, snapshot, "ROUTES_TO_SERVICE ing->svc", resolutionIngressToSvc)
	if len(snapshot.Edges) != 1 {
		t.Fatalf("edges = %v, want one deduplicated edge", edgeSet(snapshot))
	}
}

func TestBuildSkipsUnresolvedAndAmbiguousReferences(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		pod(t, "pod", "api-1", map[string]any{"secret_refs": []any{"missing", "dup"}, "node_name": "node-a"}),
		secret(t, "s-1", "dup"),
		secret(t, "s-2", "dup"),
		// Two Node facts claim node-a, so SCHEDULED_ON fails closed.
		envelope(t, cloud.KubernetesNodeFactKind, "f-n1", map[string]any{"object_id": "n1", "cluster_id": "c1", "name": "node-a"}),
		envelope(t, cloud.KubernetesNodeFactKind, "f-n2", map[string]any{"object_id": "n2", "cluster_id": "c1", "name": "node-a"}),
	)
	if len(snapshot.Edges) != 0 {
		t.Fatalf("edges = %v, want none", edgeSet(snapshot))
	}
	if snapshot.Skipped[skipUnresolved] != 1 || snapshot.Skipped[skipAmbiguous] != 2 {
		t.Fatalf("skipped = %v, want unresolved=1 ambiguous=2", snapshot.Skipped)
	}
}

func TestBuildNeverResolvesAcrossNamespaces(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		pod(t, "pod", "api-1", map[string]any{"pvc_refs": []any{"data"}}),
		envelope(t, cloud.KubernetesPersistentVolumeClaimFactKind, "f-pvc", map[string]any{
			"object_id": "pvc", "cluster_id": "c1", "namespace": "other", "name": "data",
		}),
	)
	requireNoEdge(t, snapshot, "MOUNTS_PVC pod->pvc")
	if snapshot.Skipped[skipUnresolved] != 1 {
		t.Fatalf("skipped = %v, want unresolved=1", snapshot.Skipped)
	}
}

func TestBuildRelationshipNeedsBothEndpointsObserved(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		pod(t, "pod", "api-1", nil),
		rel(t, "r1", "owner_reference", "pod", "absent-owner"),
		rel(t, "r2", "selector_match", "absent-svc", "pod"),
		rel(t, "r3", "unknown_kind", "pod", "pod"),
	)
	if len(snapshot.Edges) != 0 {
		t.Fatalf("edges = %v, want none", edgeSet(snapshot))
	}
	if snapshot.Skipped[skipEndpointMissing] != 2 {
		t.Fatalf("skipped = %v, want endpoint_missing=2 (unknown kinds are ignored)", snapshot.Skipped)
	}
}

func TestBuildGatewayRouteTLSNeedsOneParentNamespace(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
			"route_kind": "HTTPRoute", "tls_secret_names": []any{"gw-tls"},
			"parent_refs": []any{
				map[string]any{"name": "gw-a", "namespace": "infra"},
				map[string]any{"name": "gw-b", "namespace": "edge"},
			},
		}),
		secret(t, "s-gw", "gw-tls"),
	)
	requireNoEdge(t, snapshot, "USES_SECRET_REF route->s-gw")
	if snapshot.Skipped[skipAmbiguous] != 1 {
		t.Fatalf("skipped = %v, want ambiguous=1", snapshot.Skipped)
	}

	resolved := build(t,
		kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
			"route_kind": "HTTPRoute", "tls_secret_names": []any{"gw-tls"},
			"parent_refs": []any{map[string]any{"name": "gw-a", "namespace": "infra"}},
		}),
		envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-s", map[string]any{
			"object_id": "s-gw", "cluster_id": "c1", "namespace": "infra", "name": "gw-tls", "observation_source": "live_metadata",
		}),
	)
	requireEdge(t, resolved, "USES_SECRET_REF route->s-gw", resolutionTLSSecret)
}

func TestBuildGatewayRouteSkipsNonServiceBackends(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil),
		kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
			"route_kind": "HTTPRoute",
			"backend_refs": []any{
				map[string]any{"name": "api", "kind": "ServiceImport", "group": "multicluster.x-k8s.io"},
			},
		}),
	)
	requireNoEdge(t, snapshot, "ROUTES_TO_SERVICE route->svc")
}

func TestBuildNodeRowsAreMetadataOnlyAndCredentialFree(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-s", object("s", "db", map[string]any{
			"observation_source": "live_metadata", "secret_type": "Opaque", "data_keys": []any{"password"},
		})),
		kindFact(t, cloud.KubernetesGitOpsApplicationFactKind, "app", "payments", map[string]any{
			"group_version_resource": argoApplicationsGVR,
			"repo_url":               "https://user:token@git.example.com/org/repo.git?private_token=abc",
			"destination_server":     "https://user:pass@kubernetes.default.svc?token=xyz",
			"sources": []any{
				map[string]any{"repo_url": "https://user:pw@git.example.com/org/charts.git#frag", "path": "charts"},
			},
		}),
		kindFact(t, cloud.KubernetesGitOpsApplicationFactKind, "app-bad", "broken", map[string]any{
			"repo_url":           "git.example.com/org/repo?token=abc",
			"destination_server": "eks.example.com?token=leak",
		}),
		envelope(t, cloud.KubernetesNodeFactKind, "f-node", map[string]any{
			"object_id": "node", "cluster_id": "c1", "name": "node-a", "provider_id": "aws:///us-east-1a/i-0abc123",
		}),
	)
	secretRow := snapshot.Nodes[secretLabel][0]
	if _, ok := secretRow["data_keys"]; ok {
		t.Fatal("secret row carries data_keys; topology secrets are metadata-only")
	}
	if secretRow["observation_source"] != "live_metadata" || secretRow["secret_type"] != "Opaque" {
		t.Fatalf("secret row = %v", secretRow)
	}
	apps := snapshot.Nodes[gitOpsApplicationLabel]
	if got := apps[0]["repo_url"]; got != "https://git.example.com/org/repo.git" {
		t.Fatalf("repo_url = %v, want credentials stripped", got)
	}
	if got := apps[0]["destination_server"]; got != "https://kubernetes.default.svc" {
		t.Fatalf("destination_server = %v, want https://kubernetes.default.svc", got)
	}
	if got := apps[0]["destination_cluster_id"]; got != "c1" {
		t.Fatalf("destination_cluster_id = %v, want c1 (in-cluster server)", got)
	}
	if got := rowStrings(apps[0], "source_repo_urls"); len(got) != 2 || got[0] != "https://git.example.com/org/charts.git" || got[1] != "https://git.example.com/org/repo.git" {
		t.Fatalf("source_repo_urls = %v, want stripped sorted union", got)
	}
	if got := apps[1]["repo_url"]; got != nil {
		t.Fatalf("unparseable repo_url = %v, want dropped (fail closed)", got)
	}
	if got := apps[1]["destination_server"]; got != nil {
		t.Fatalf("unparseable destination_server = %v, want dropped (fail closed)", got)
	}
	if got := apps[1]["destination_cluster_id"]; got != nil {
		t.Fatalf("unparseable destination_cluster_id = %v, want nil", got)
	}
	if got := snapshot.Nodes[nodeLabel][0]["instance_id"]; got != "i-0abc123" {
		t.Fatalf("instance_id = %v, want i-0abc123", got)
	}
}

// TestBuildGitOpsApplicationFromFactschemaRoundTrip proves the typed
// multi-source and destination fields survive a real factschema
// Encode -> schemadecode Decode round-trip and land on the topology row
// through objects.ExtractGitOpsExtras.
func TestBuildGitOpsApplicationFromFactschemaRoundTrip(t *testing.T) {
	t.Parallel()

	clusterID := "c1"
	namespace := "payments"
	name := "payments-api"
	gvr := argoApplicationsGVR
	repoURL := "https://tok:pass@github.com/acme/values.git?private_token=x"
	destServer := "https://12345.gr7.us-east-1.eks.amazonaws.com"
	destName := "spoke-prod"
	destClusterID := "spoke-a"
	want := kuberneteslivev1.GitOpsApplication{
		ObjectID:             "app-rt",
		ClusterID:            &clusterID,
		Namespace:            &namespace,
		Name:                 &name,
		GroupVersionResource: &gvr,
		RepoURL:              &repoURL,
		DestinationServer:    &destServer,
		DestinationName:      &destName,
		DestinationClusterID: &destClusterID,
		Sources: []kuberneteslivev1.GitOpsSource{
			{RepoURL: "https://user:pw@github.com/acme/charts.git#frag", Path: "charts/api", Chart: "api", TargetRevision: "1.2.3", Ref: "values"},
		},
		SourceRepoURLs: []string{"https://github.com/acme/extra.git?token=drop"},
	}
	payload, err := factschema.EncodeKubernetesLiveGitOpsApplication(want)
	if err != nil {
		t.Fatalf("EncodeKubernetesLiveGitOpsApplication: %v", err)
	}
	env := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-app-rt", payload)
	decoded, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
	if err != nil {
		t.Fatalf("DecodeKubernetesLiveGitOpsApplication: %v", err)
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("decoded = %#v, want round-trip %#v", decoded, want)
	}

	apps := build(t, env).Nodes[gitOpsApplicationLabel]
	if len(apps) != 1 {
		t.Fatalf("apps = %v, want one row", apps)
	}
	if got := apps[0]["destination_cluster_id"]; got != "spoke-a" {
		t.Fatalf("destination_cluster_id = %v, want spoke-a", got)
	}
	wantURLs := []string{"https://github.com/acme/charts.git", "https://github.com/acme/extra.git", "https://github.com/acme/values.git"}
	if got := rowStrings(apps[0], "source_repo_urls"); !reflect.DeepEqual(got, wantURLs) {
		t.Fatalf("source_repo_urls = %v, want %v", got, wantURLs)
	}
}

func TestBuildCopiesBoundVolumeCSIOntoClaim(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		kindFact(t, cloud.KubernetesPersistentVolumeClaimFactKind, "pvc", "data", map[string]any{"volume_name": "pv-1"}),
		envelope(t, cloud.KubernetesPersistentVolumeFactKind, "f-pv", map[string]any{
			"object_id": "pv", "cluster_id": "c1", "name": "pv-1", "csi_driver": "ebs.csi.aws.com", "csi_volume_handle": "vol-0abc",
		}),
	)
	row := snapshot.Nodes[pvcLabel][0]
	if row["csi_driver"] != "ebs.csi.aws.com" || row["csi_volume_handle"] != "vol-0abc" {
		t.Fatalf("pvc row = %v", row)
	}
}

func TestBuildSkipsTombstonesAndQuarantinesMalformedFacts(t *testing.T) {
	t.Parallel()
	gone := kindFact(t, cloud.KubernetesServiceFactKind, "svc-gone", "old", nil)
	gone.IsTombstone = true
	malformed := envelope(t, cloud.KubernetesServiceFactKind, "f-bad", map[string]any{"name": "no-object-id"})
	snapshot := build(t, gone, malformed, kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil))
	if got := len(snapshot.Nodes[serviceLabel]); got != 1 {
		t.Fatalf("service rows = %d, want 1 (tombstone dropped)", got)
	}
	if len(snapshot.Quarantined) != 1 || snapshot.Quarantined[0].FactID != "f-bad" {
		t.Fatalf("quarantined = %+v, want f-bad", snapshot.Quarantined)
	}
}

func TestBuildKeepsLatestObservationForDuplicateUID(t *testing.T) {
	t.Parallel()
	older := kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", map[string]any{"type": "ClusterIP"})
	newer := kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", map[string]any{"type": "LoadBalancer"})
	newer.FactID, newer.ObservedAt = "f-newer", testObserved.Add(time.Minute)
	for _, order := range [][]facts.Envelope{{older, newer}, {newer, older}} {
		rows := build(t, order...).Nodes[serviceLabel]
		if len(rows) != 1 || rows[0]["service_type"] != "LoadBalancer" {
			t.Fatalf("rows = %v, want the newer observation regardless of order", rows)
		}
	}
}

// fullFixture is one generation holding every intra-cluster edge type.
func fullFixture(t *testing.T) []facts.Envelope {
	t.Helper()
	return []facts.Envelope{
		pod(t, "deploy", "api", map[string]any{
			"annotations": map[string]any{"argocd.argoproj.io/tracking-id": "payments-api:apps/Deployment:payments/api"},
		}),
		kindFact(t, cloud.KubernetesGitOpsApplicationFactKind, "app", "payments-api", map[string]any{
			"group_version_resource": "argoproj.io/v1alpha1/applications", "controller_kind": "argocd",
			"repo_url": "https://github.com/acme/payments.git",
		}),
		pod(t, "pod", "api-1", map[string]any{
			"node_name": "node-a", "pvc_refs": []any{"data"}, "secret_refs": []any{"db-creds"},
		}),
		rel(t, "r1", "owner_reference", "pod", "deploy"),
		kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil),
		rel(t, "r2", "selector_match", "svc", "pod"),
		kindFact(t, cloud.KubernetesIngressFactKind, "ing", "web", map[string]any{
			"paths": []any{map[string]any{"backend_service": "api"}}, "tls_secret_names": []any{"web-tls"},
		}),
		kindFact(t, cloud.KubernetesGatewayRouteFactKind, "route", "web-route", map[string]any{
			"route_kind": "HTTPRoute", "backend_refs": []any{map[string]any{"name": "api"}},
			"parent_refs": []any{map[string]any{"name": "gw"}}, "tls_secret_names": []any{"gw-tls"},
		}),
		envelope(t, cloud.KubernetesNodeFactKind, "f-node", map[string]any{"object_id": "node", "cluster_id": "c1", "name": "node-a"}),
		kindFact(t, cloud.KubernetesPersistentVolumeClaimFactKind, "pvc", "data", nil),
		secret(t, "s-db", "db-creds"),
		secret(t, "s-web", "web-tls"),
		secret(t, "s-gw", "gw-tls"),
		secret(t, "s-target", "synced"),
		kindFact(t, cloud.KubernetesExternalSecretFactKind, "es", "sync", map[string]any{
			"source_kind": "ExternalSecret", "target_secret_name": "synced",
		}),
	}
}

// TestBuildIsDeterministicUnderReplayAndReorder proves a replayed or
// reordered generation builds byte-identical rows, so a retried intent MERGEs
// the same graph state instead of drifting.
func TestBuildIsDeterministicUnderReplayAndReorder(t *testing.T) {
	t.Parallel()
	envs := fullFixture(t)
	want := fmt.Sprintf("%v", build(t, envs...))
	reversed := make([]facts.Envelope, 0, len(envs)*2)
	for i := len(envs) - 1; i >= 0; i-- {
		reversed = append(reversed, envs[i])
	}
	reversed = append(reversed, envs...) // duplicated delivery
	if got := fmt.Sprintf("%v", build(t, reversed...)); got != want {
		t.Fatalf("reordered and duplicated build differs:\n got %s\nwant %s", got, want)
	}
}
