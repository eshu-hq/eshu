// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func warningEnv(t *testing.T, id, clusterID, reason, resourceScope string) facts.Envelope {
	t.Helper()
	p := map[string]any{"cluster_id": clusterID, "reason": reason}
	if resourceScope != "" {
		p["resource_scope"] = resourceScope
	}
	return envelope(t, cloud.KubernetesWarningFactKind, id, p)
}

func TestProjectPartialSnapshotPrunesUnwarnedObservedStaticKinds(t *testing.T) {
	t.Parallel()

	envs := []facts.Envelope{
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-pod", objectPayload("pod-1", map[string]any{"group_version_resource": "core/v1/pods"})),
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-rs", objectPayload("rs-1", map[string]any{"group_version_resource": "apps/v1/replicasets"})),
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-dep", objectPayload("dep-1", map[string]any{"group_version_resource": "apps/v1/deployments"})),
		envelope(t, cloud.KubernetesServiceFactKind, "f-svc", objectPayload("svc-1", nil)),
		envelope(t, cloud.KubernetesNodeFactKind, "f-node", objectPayload("node-1", nil)),
		envelope(t, cloud.KubernetesExternalSecretFactKind, "f-es", objectPayload("es-1", map[string]any{"source_kind": "ExternalSecret"})),
		envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-sec", objectPayload("sec-1", map[string]any{"observation_source": "inferred_ref"})),
		envelope(t, cloud.KubernetesPlatformResourceFactKind, "f-xp", objectPayload("xp-1", map[string]any{
			"family":                 "crossplane",
			"group_version_resource": "aws.example.io/v1alpha1/xgeneratedawssecrets",
			"kind":                   "XGeneratedAwsSecret",
		})),
		warningEnv(t, "w-xp", "c1", "forbidden_resource", "crossplane_composites"),
		warningEnv(t, "w-xpm", "c1", "partial_list", "crossplane_managed_resources"),
		warningEnv(t, "w-nodes", "c1", "forbidden_resource", "nodes"),
		warningEnv(t, "w-es", "c1", "forbidden_resource", "externalsecrets"),
		warningEnv(t, "w-owner", "c1", "invalid_owner_reference", "functionrevision"),
	}

	result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: false, Envelopes: envs})
	if result.Complete || w.writes[0].Complete {
		t.Fatalf("partial snapshot marked Complete=true")
	}
	// Node (warned), ExternalSecret (warned), Secret (depends on externalsecrets),
	// and XGeneratedAwsSecret (dynamic Crossplane kind) must NOT be pruned.
	wantKinds := []string{"Deployment", "Pod", "ReplicaSet", "Service"}
	if !slices.Equal(w.writes[0].PruneKinds, wantKinds) {
		t.Fatalf("PruneKinds = %v, want %v", w.writes[0].PruneKinds, wantKinds)
	}
}

func TestProjectPartialSnapshotPrunesSecretOnlyWhenAllSourceScopesUnwarned(t *testing.T) {
	t.Parallel()

	base := []facts.Envelope{
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-pod", objectPayload("pod-1", map[string]any{"group_version_resource": "core/v1/pods"})),
		envelope(t, cloud.KubernetesServiceFactKind, "f-svc", objectPayload("svc-1", nil)),
		envelope(t, cloud.KubernetesExternalSecretFactKind, "f-es", objectPayload("es-1", map[string]any{"source_kind": "ExternalSecret"})),
		envelope(t, cloud.KubernetesExternalSecretFactKind, "f-spc", objectPayload("spc-1", map[string]any{"source_kind": "SecretProviderClass"})),
		envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-sec", objectPayload("sec-1", map[string]any{"observation_source": "inferred_ref"})),
		warningEnv(t, "w-xp", "c1", "forbidden_resource", "crossplane_composites"),
	}
	_, w := project(t, Request{ClusterID: "c1", ReconcileComplete: false, Envelopes: base})
	want := []string{"ExternalSecret", "Pod", "Secret", "SecretProviderClass", "Service"}
	if !slices.Equal(w.writes[0].PruneKinds, want) {
		t.Fatalf("all secret sources unwarned: PruneKinds = %v, want %v", w.writes[0].PruneKinds, want)
	}

	// Every one of the ten collector scopes that feeds addSecretReferences must
	// independently keep Secret out of PruneKinds when warned, while unrelated
	// unwarned kinds (Service) still prune.
	secretSourceScopes := []string{
		"pods",
		"deployments",
		"replicasets",
		"statefulsets",
		"daemonsets",
		"jobs",
		"cronjobs",
		"ingresses",
		"externalsecrets",
		"secretproviderclasses",
	}
	for _, scope := range secretSourceScopes {
		t.Run("warn_"+scope, func(t *testing.T) {
			t.Parallel()
			withWarn := append(slices.Clone(base), warningEnv(t, "w-"+scope, "c1", "forbidden_resource", scope))
			_, got := project(t, Request{ClusterID: "c1", ReconcileComplete: false, Envelopes: withWarn})
			if slices.Contains(got.writes[0].PruneKinds, "Secret") {
				t.Fatalf("scope %q warned: Secret must not enter PruneKinds (%v)", scope, got.writes[0].PruneKinds)
			}
			if !slices.Contains(got.writes[0].PruneKinds, "Service") {
				t.Fatalf("scope %q warned: unrelated Service should still prune (%v)", scope, got.writes[0].PruneKinds)
			}
			if scope == "secretproviderclasses" && slices.Contains(got.writes[0].PruneKinds, "SecretProviderClass") {
				t.Fatalf("secretproviderclasses warned: SecretProviderClass must not enter PruneKinds (%v)", got.writes[0].PruneKinds)
			}
			if scope == "externalsecrets" && slices.Contains(got.writes[0].PruneKinds, "ExternalSecret") {
				t.Fatalf("externalsecrets warned: ExternalSecret must not enter PruneKinds (%v)", got.writes[0].PruneKinds)
			}
			if scope == "pods" && slices.Contains(got.writes[0].PruneKinds, "Pod") {
				t.Fatalf("pods warned: Pod must not enter PruneKinds (%v)", got.writes[0].PruneKinds)
			}
		})
	}
}

func TestProjectPartialSnapshotSupportsCanonicalGVRWarningScopes(t *testing.T) {
	t.Parallel()

	envs := []facts.Envelope{
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-pod", objectPayload("pod-1", map[string]any{"group_version_resource": "core/v1/pods"})),
		envelope(t, cloud.KubernetesPodTemplateFactKind, "f-dep", objectPayload("dep-1", map[string]any{"group_version_resource": "apps/v1/deployments"})),
		envelope(t, cloud.KubernetesServiceFactKind, "f-svc", objectPayload("svc-1", nil)),
		envelope(t, cloud.KubernetesNodeFactKind, "f-node", objectPayload("node-1", nil)),
		envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-sec", objectPayload("sec-1", map[string]any{"observation_source": "inferred_ref"})),
		envelope(t, cloud.KubernetesPlatformResourceFactKind, "f-pc", objectPayload("pc-1", map[string]any{
			"family":                 "crossplane",
			"group_version_resource": "aws.upbound.io/v1beta1/providerconfigs",
			"kind":                   "ProviderConfig",
		})),
		warningEnv(t, "w-rbac", "c1", "forbidden_resource", "rbac.authorization.k8s.io/v1/clusterroles"),
		warningEnv(t, "w-nodes", "c1", "forbidden_resource", "core/v1/nodes"),
		warningEnv(t, "w-dep", "c1", "forbidden_resource", "apps/v1/deployments"),
		warningEnv(t, "w-pc-upbound", "c1", "forbidden_resource", "aws.upbound.io/v1beta1/providerconfigs"),
		warningEnv(t, "w-pc-xp", "c1", "forbidden_resource", "aws.crossplane.io/v1beta1/providerconfigs"),
	}
	_, w := project(t, Request{ClusterID: "c1", ReconcileComplete: false, Envelopes: envs})
	want := []string{"Pod", "Service"}
	if !slices.Equal(w.writes[0].PruneKinds, want) {
		t.Fatalf("canonical GVR warnings: PruneKinds = %v, want %v", w.writes[0].PruneKinds, want)
	}
}

func TestProjectPartialSnapshotFailsClosedOnUnsafeOrMissingWarnings(t *testing.T) {
	t.Parallel()

	pod := envelope(t, cloud.KubernetesPodTemplateFactKind, "f-pod", objectPayload("pod-1", map[string]any{"group_version_resource": "core/v1/pods"}))
	safeWarn := warningEnv(t, "w-safe", "c1", "forbidden_resource", "crossplane_composites")
	tombstoneWarn := warningEnv(t, "w-tomb", "c1", "forbidden_resource", "crossplane_composites")
	tombstoneWarn.IsTombstone = true
	badSecret := envelope(t, cloud.KubernetesSecretMetadataFactKind, "f-bad", objectPayload("sec-bad", map[string]any{"observation_source": "guessed"}))

	cases := []struct {
		name string
		envs []facts.Envelope
	}{
		{"no warnings", []facts.Envelope{pod}},
		{"only tombstoned warning", []facts.Envelope{pod, tombstoneWarn}},
		{"only benign warnings", []facts.Envelope{
			pod,
			warningEnv(t, "w-benign-own", "c1", "invalid_owner_reference", "functionrevision"),
			warningEnv(t, "w-benign-sel", "c1", "selector_ambiguous", "ingresses"),
		}},
		{"namespaces bare warning", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-ns", "c1", "forbidden_resource", "namespaces")}},
		{"namespaces gvr warning", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-ns", "c1", "forbidden_resource", "core/v1/namespaces")}},
		{"blank resource_scope", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-blank", "c1", "forbidden_resource", "")}},
		{"unknown bare scope", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-unk", "c1", "forbidden_resource", "mystery_resources")}},
		{"unknown gvr group", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-unk-gvr", "c1", "forbidden_resource", "custom.example.com/v1/services")}},
		{"malformed gvr empty group", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-mal0", "c1", "forbidden_resource", "/v1/nodes")}},
		{"malformed gvr empty version", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-mal1", "c1", "forbidden_resource", "core//nodes")}},
		{"malformed gvr trailing slash", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-mal2", "c1", "forbidden_resource", "core/v1/")}},
		{"malformed gvr two segments", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-mal3", "c1", "forbidden_resource", "core/v1")}},
		{"malformed gvr four segments", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-mal4", "c1", "forbidden_resource", "core/v1/nodes/extra")}},
		{"providerconfigs bare crossplane suffix", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-pc1", "c1", "forbidden_resource", ".crossplane.io/v1/providerconfigs")}},
		{"providerconfigs bare upbound suffix", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-pc2", "c1", "forbidden_resource", ".upbound.io/v1/providerconfigs")}},
		{"upbound non-providerconfigs resource", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-pc3", "c1", "forbidden_resource", "aws.upbound.io/v1/buckets")}},
		{"foreign cluster safe warning", []facts.Envelope{pod, warningEnv(t, "w-foreign", "other-cluster", "forbidden_resource", "crossplane_composites")}},
		{"foreign cluster invalid_owner_reference", []facts.Envelope{pod, safeWarn, warningEnv(t, "w-foreign-own", "other-cluster", "invalid_owner_reference", "functionrevision")}},
		{"quarantined object blocks partial prune", []facts.Envelope{pod, safeWarn, badSecret}},
		{"empty rows with safe warning", []facts.Envelope{safeWarn}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, w := project(t, Request{ClusterID: "c1", ReconcileComplete: false, Envelopes: tc.envs})
			if len(w.writes) == 0 {
				return
			}
			if w.writes[0].Complete || len(w.writes[0].PruneKinds) != 0 {
				t.Fatalf("%s: Complete=%v PruneKinds=%v, want false and empty", tc.name, w.writes[0].Complete, w.writes[0].PruneKinds)
			}
		})
	}
}

func TestProjectCompleteSnapshotLeavesPruneKindsEmpty(t *testing.T) {
	t.Parallel()
	pod := envelope(t, cloud.KubernetesPodTemplateFactKind, "f-pod", objectPayload("pod-1", map[string]any{"group_version_resource": "core/v1/pods"}))
	result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{pod}})
	if !result.Complete || !w.writes[0].Complete || len(w.writes[0].PruneKinds) != 0 {
		t.Fatalf("complete snapshot: result.Complete=%v write.Complete=%v PruneKinds=%v", result.Complete, w.writes[0].Complete, w.writes[0].PruneKinds)
	}
}

func TestComputePartialPruneKindsGuardsBlankClusterID(t *testing.T) {
	t.Parallel()
	warnings := []collectionWarning{{clusterID: "", reason: "forbidden_resource", resourceScope: "crossplane_composites"}}
	rows := []pgkubernetes.Object{{Kind: "Pod"}}
	if got := computePartialPruneKinds("", warnings, rows); len(got) != 0 {
		t.Fatalf("blank clusterID PruneKinds = %v, want empty", got)
	}
}
