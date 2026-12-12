// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

var testObserved = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

type fakeWriter struct {
	writes []pgkubernetes.GenerationWrite
	err    error
}

func (f *fakeWriter) ReplaceClusterGeneration(_ context.Context, w pgkubernetes.GenerationWrite) (pgkubernetes.WriteResult, error) {
	f.writes = append(f.writes, w)
	if f.err != nil {
		return pgkubernetes.WriteResult{}, f.err
	}
	return pgkubernetes.WriteResult{Upserted: int64(len(w.Objects)), PruneStatus: pgkubernetes.PruneStatusNotComplete}, nil
}

func envelope(t *testing.T, kind, factID string, payload map[string]any) facts.Envelope {
	t.Helper()
	version, ok := cloud.KubernetesLiveSchemaVersion(kind)
	if !ok {
		t.Fatalf("no schema version for %s", kind)
	}
	return facts.Envelope{
		FactID: factID, FactKind: kind, SchemaVersion: version,
		ObservedAt: testObserved, Payload: payload,
	}
}

func objectPayload(objectID string, extra map[string]any) map[string]any {
	p := map[string]any{"object_id": objectID, "cluster_id": "c1", "namespace": "payments", "name": "n-" + objectID}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func project(t *testing.T, req Request) (Result, *fakeWriter) {
	t.Helper()
	w := &fakeWriter{}
	if req.ScopeID == "" {
		req.ScopeID, req.GenerationID = "scope-1", "gen-1"
	}
	result, err := NewProjector(w, nil).Project(context.Background(), req)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	return result, w
}

func rowsByID(w *fakeWriter) map[string]pgkubernetes.Object {
	out := map[string]pgkubernetes.Object{}
	for _, write := range w.writes {
		for _, o := range write.Objects {
			out[o.ObjectID] = o
		}
	}
	return out
}

func TestProjectMapsEveryObjectKind(t *testing.T) {
	cases := []struct {
		kind, wantKind string
		extra          map[string]any
	}{
		{cloud.KubernetesPodTemplateFactKind, "Deployment", map[string]any{"group_version_resource": "apps/v1/deployments"}},
		{cloud.KubernetesNamespaceFactKind, "Namespace", nil},
		{cloud.KubernetesServiceFactKind, "Service", map[string]any{"group_version_resource": "core/v1/services"}},
		{cloud.KubernetesIngressFactKind, "Ingress", nil},
		{cloud.KubernetesNodeFactKind, "Node", nil},
		{cloud.KubernetesPersistentVolumeClaimFactKind, "PersistentVolumeClaim", nil},
		{cloud.KubernetesPersistentVolumeFactKind, "PersistentVolume", nil},
		{cloud.KubernetesConfigMapMetadataFactKind, "ConfigMap", nil},
		{cloud.KubernetesSecretMetadataFactKind, "Secret", map[string]any{"observation_source": "live_metadata"}},
		{cloud.KubernetesNetworkPolicyFactKind, "NetworkPolicy", nil},
		{cloud.KubernetesHPAFactKind, "HorizontalPodAutoscaler", nil},
		{cloud.KubernetesPDBFactKind, "PodDisruptionBudget", nil},
		{cloud.KubernetesExternalSecretFactKind, "SecretProviderClass", map[string]any{"source_kind": "SecretProviderClass"}},
		{cloud.KubernetesGatewayRouteFactKind, "HTTPRoute", map[string]any{"route_kind": "HTTPRoute"}},
		{cloud.KubernetesGitOpsApplicationFactKind, "Application", map[string]any{"group_version_resource": "argoproj.io/v1alpha1/applications"}},
		{cloud.KubernetesPlatformResourceFactKind, "NodePool", map[string]any{"family": "karpenter", "group_version_resource": "karpenter.sh/v1/nodepools", "kind": "NodePool"}},
	}
	if len(cases) != len(objectFactKinds) {
		t.Fatalf("test covers %d kinds, projector handles %d", len(cases), len(objectFactKinds))
	}
	envs := make([]facts.Envelope, 0, len(cases))
	for _, c := range cases {
		envs = append(envs, envelope(t, c.kind, "f-"+c.kind, objectPayload(c.kind, c.extra)))
	}
	result, w := project(t, Request{ClusterID: "c1", Envelopes: envs})
	if len(result.Quarantined) != 0 {
		t.Fatalf("quarantined = %+v", result.Quarantined)
	}
	rows := rowsByID(w)
	for _, c := range cases {
		row, ok := rows[c.kind]
		if !ok {
			t.Errorf("%s projected no row", c.kind)
			continue
		}
		if row.Kind != c.wantKind || row.ClusterID != "c1" || !row.ObservedAt.Equal(testObserved) {
			t.Errorf("%s row = kind %q cluster %q observed %v, want kind %q", c.kind, row.Kind, row.ClusterID, row.ObservedAt, c.wantKind)
		}
	}
	if got := rows[cloud.KubernetesPodTemplateFactKind]; got.APIVersion != "apps/v1" || got.WorkloadID != got.ObjectID {
		t.Errorf("pod_template api_version=%q workload_id=%q", got.APIVersion, got.WorkloadID)
	}
	if got := rows[cloud.KubernetesServiceFactKind]; got.APIVersion != "v1" {
		t.Errorf("core service api_version = %q, want v1", got.APIVersion)
	}
	if got := rows[cloud.KubernetesNamespaceFactKind]; got.Name != "payments" || got.Namespace != "" {
		t.Errorf("namespace row name=%q namespace=%q, want cluster-scoped payments", got.Name, got.Namespace)
	}
	if got := rows[cloud.KubernetesSecretMetadataFactKind]; got.ObservationSource != "live_metadata" {
		t.Errorf("secret observation_source = %q", got.ObservationSource)
	}
}

func TestProjectCompleteness(t *testing.T) {
	warning := func(reason string) facts.Envelope {
		return envelope(t, cloud.KubernetesWarningFactKind, "w-"+reason, map[string]any{"reason": reason, "cluster_id": "c1"})
	}
	svc := envelope(t, cloud.KubernetesServiceFactKind, "svc", objectPayload("svc", nil))
	badSecret := envelope(t, cloud.KubernetesSecretMetadataFactKind, "sec", objectPayload("sec", map[string]any{"observation_source": "guessed"}))
	cases := []struct {
		name     string
		complete bool
		envs     []facts.Envelope
		want     bool
	}{
		{"complete no warnings", true, []facts.Envelope{svc}, true},
		{"complete benign warnings", true, []facts.Envelope{svc, warning("selector_ambiguous"), warning("invalid_owner_reference")}, true},
		{"forbidden resource", true, []facts.Envelope{svc, warning("forbidden_resource")}, false},
		{"partial list", true, []facts.Envelope{svc, warning("partial_list")}, false},
		{"unknown reason default-deny", true, []facts.Envelope{svc, warning("brand_new_reason")}, false},
		{"quarantined fact", true, []facts.Envelope{svc, badSecret}, false},
		{"not marked complete", false, []facts.Envelope{svc}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: c.complete, Envelopes: c.envs})
			if result.Complete != c.want || w.writes[0].Complete != c.want {
				t.Fatalf("complete = %v (write %v), want %v", result.Complete, w.writes[0].Complete, c.want)
			}
		})
	}
}

func TestProjectSecretObservationSourceDefaultDeny(t *testing.T) {
	for _, source := range []string{"", "guessed", "LIVE_METADATA", " live_metadata "} {
		env := envelope(t, cloud.KubernetesSecretMetadataFactKind, "sec", objectPayload("sec", map[string]any{"observation_source": source}))
		result, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{env}})
		if len(result.Quarantined) != 1 || result.Quarantined[0].Field != "observation_source" {
			t.Fatalf("source %q quarantined = %+v, want observation_source", source, result.Quarantined)
		}
		if len(rowsByID(w)) != 0 {
			t.Fatalf("source %q stored a row", source)
		}
	}
	env := envelope(t, cloud.KubernetesSecretMetadataFactKind, "sec", objectPayload("sec", map[string]any{"observation_source": "inferred_ref"}))
	if _, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{env}}); rowsByID(w)["sec"].ObservationSource != "inferred_ref" {
		t.Fatal("inferred_ref secret was not projected")
	}
}

func TestProjectClusterResolution(t *testing.T) {
	other := objectPayload("b", nil)
	other["cluster_id"] = "c2"
	mixed := []facts.Envelope{
		envelope(t, cloud.KubernetesServiceFactKind, "a", objectPayload("a", nil)),
		envelope(t, cloud.KubernetesServiceFactKind, "b", other),
	}
	result, w := project(t, Request{ClusterID: "c1", Envelopes: mixed})
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "b" || result.Quarantined[0].Field != "cluster_id" {
		t.Fatalf("mismatched cluster quarantine = %+v", result.Quarantined)
	}
	if _, ok := rowsByID(w)["b"]; ok {
		t.Fatal("mismatched-cluster object was stored")
	}

	if _, err := NewProjector(&fakeWriter{}, nil).Project(context.Background(), Request{ScopeID: "s", GenerationID: "g", Envelopes: mixed}); !errors.Is(err, ErrConflictingClusters) {
		t.Fatalf("conflicting clusters err = %v", err)
	}

	result, w = project(t, Request{Envelopes: mixed[:1]})
	if result.ClusterID != "c1" || len(rowsByID(w)) != 1 {
		t.Fatalf("fact cluster fallback = %+v", result)
	}

	noCluster := objectPayload("x", nil)
	delete(noCluster, "cluster_id")
	result, w = project(t, Request{Envelopes: []facts.Envelope{envelope(t, cloud.KubernetesServiceFactKind, "x", noCluster)}})
	if result.PruneStatus != PruneStatusNoCluster || len(w.writes) != 0 || len(result.Quarantined) != 1 {
		t.Fatalf("no-cluster result = %+v writes=%d", result, len(w.writes))
	}
}

func TestProjectTombstonesWatermarkAndToken(t *testing.T) {
	older := envelope(t, cloud.KubernetesServiceFactKind, "a", objectPayload("a", nil))
	older.ObservedAt = testObserved.Add(-time.Minute)
	older.FencingToken = 3
	tomb := envelope(t, cloud.KubernetesServiceFactKind, "t", map[string]any{"object_id": "gone"})
	tomb.IsTombstone = true
	tomb.FencingToken = 7
	badTomb := envelope(t, cloud.KubernetesServiceFactKind, "bt", map[string]any{})
	badTomb.IsTombstone = true

	result, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{older, tomb, badTomb}})
	write := w.writes[0]
	if len(write.Deletions) != 1 || write.Deletions[0].ObjectID != "gone" || write.Deletions[0].FencingToken != 7 {
		t.Fatalf("deletions = %+v", write.Deletions)
	}
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "bt" {
		t.Fatalf("tombstone without object_id quarantine = %+v", result.Quarantined)
	}
	if write.FencingToken != 7 || !write.PruneWatermark.Equal(older.ObservedAt) {
		t.Fatalf("fencing=%d watermark=%v, want 7 and %v", write.FencingToken, write.PruneWatermark, older.ObservedAt)
	}
}

func TestProjectJoinsEnvironmentAndNodeType(t *testing.T) {
	pod := envelope(t, cloud.KubernetesPodTemplateFactKind, "pod", objectPayload("pod", map[string]any{
		"group_version_resource": "core/v1/pods", "node_name": "node-a",
	}))
	node := objectPayload("node", map[string]any{"instance_type": "m7g.large"})
	node["name"] = "node-a"
	ns := envelope(t, cloud.KubernetesNamespaceFactKind, "ns", objectPayload("ns", nil))
	_, w := project(t, Request{
		ClusterID:             "c1",
		Envelopes:             []facts.Envelope{pod, envelope(t, cloud.KubernetesNodeFactKind, "node", node), ns},
		NamespaceEnvironments: map[string]string{"payments": "prod"},
	})
	rows := rowsByID(w)
	if rows["pod"].Environment != "prod" || rows["pod"].NodeInstanceType != "m7g.large" || rows["pod"].Kind != "Pod" {
		t.Fatalf("pod row = %+v", rows["pod"])
	}
	if rows["ns"].Environment != "prod" {
		t.Fatalf("namespace row environment = %q", rows["ns"].Environment)
	}
	if rows["node"].Environment != "" {
		t.Fatalf("cluster-scoped node got environment %q", rows["node"].Environment)
	}
}

func TestProjectArgoAppAndURLCredentials(t *testing.T) {
	svc := envelope(t, cloud.KubernetesServiceFactKind, "svc", objectPayload("svc", map[string]any{
		"annotations": map[string]any{argoTrackingAnnotation: "checkout:/Service:payments/svc", "other": "x"},
	}))
	app := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "app", objectPayload("app", map[string]any{
		"controller_kind": "argocd", "repo_url": "https://user:s3cret@git.example/org/repo.git",
	}))
	flux := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "flux", objectPayload("flux", map[string]any{"controller_kind": "flux"}))
	_, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{svc, app, flux}})
	rows := rowsByID(w)
	if rows["svc"].ArgoCDApp != "checkout" || rows["app"].ArgoCDApp != "n-app" || rows["flux"].ArgoCDApp != "" {
		t.Fatalf("argocd_app svc=%q app=%q flux=%q", rows["svc"].ArgoCDApp, rows["app"].ArgoCDApp, rows["flux"].ArgoCDApp)
	}
	if got := rows["app"].MetadataSummary["repo_url"]; got != "https://git.example/org/repo.git" {
		t.Fatalf("repo_url = %v, want credentials stripped", got)
	}
}

func TestProjectWrapsWriterError(t *testing.T) {
	sentinel := errors.New("boom")
	_, err := NewProjector(&fakeWriter{err: sentinel}, nil).Project(context.Background(), Request{
		ScopeID: "s", GenerationID: "g", ClusterID: "c1",
		Envelopes: []facts.Envelope{envelope(t, cloud.KubernetesServiceFactKind, "a", objectPayload("a", nil))},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped writer error", err)
	}
}

func TestFactKindsCoverObjectsAndWarning(t *testing.T) {
	kinds := FactKinds()
	if !slices.Contains(kinds, cloud.KubernetesWarningFactKind) || len(kinds) != len(objectFactKinds)+1 {
		t.Fatalf("FactKinds = %v", kinds)
	}
	if IsObjectFactKind(cloud.KubernetesRelationshipFactKind) || IsObjectFactKind(cloud.KubernetesWarningFactKind) {
		t.Fatal("relationship and warning are not object kinds")
	}
}
