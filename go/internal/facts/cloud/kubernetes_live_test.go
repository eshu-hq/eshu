// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

func TestKubernetesLiveFactKindRegistry(t *testing.T) {
	t.Parallel()

	wantKinds := []string{
		KubernetesPodTemplateFactKind,
		KubernetesRelationshipFactKind,
		KubernetesWarningFactKind,
		KubernetesNamespaceFactKind,
		KubernetesServiceFactKind,
		KubernetesIngressFactKind,
		KubernetesNodeFactKind,
		KubernetesPersistentVolumeClaimFactKind,
		KubernetesPersistentVolumeFactKind,
		KubernetesConfigMapMetadataFactKind,
		KubernetesSecretMetadataFactKind,
		KubernetesNetworkPolicyFactKind,
		KubernetesHPAFactKind,
		KubernetesPDBFactKind,
		KubernetesExternalSecretFactKind,
		KubernetesGatewayRouteFactKind,
		KubernetesGitOpsApplicationFactKind,
		KubernetesPlatformResourceFactKind,
	}

	gotKinds := KubernetesLiveFactKinds()
	if len(gotKinds) != len(wantKinds) {
		t.Fatalf("KubernetesLiveFactKinds() len = %d, want %d: %#v", len(gotKinds), len(wantKinds), gotKinds)
	}
	for i, want := range wantKinds {
		if gotKinds[i] != want {
			t.Fatalf("KubernetesLiveFactKinds()[%d] = %q, want %q", i, gotKinds[i], want)
		}
		version, ok := KubernetesLiveSchemaVersion(want)
		if !ok {
			t.Fatalf("KubernetesLiveSchemaVersion(%q) ok = false, want true", want)
		}
		wantVersions := map[string]string{
			KubernetesPodTemplateFactKind:           KubernetesPodTemplateSchemaVersion,
			KubernetesRelationshipFactKind:          KubernetesRelationshipSchemaVersion,
			KubernetesWarningFactKind:               KubernetesWarningSchemaVersion,
			KubernetesNamespaceFactKind:             KubernetesNamespaceSchemaVersion,
			KubernetesServiceFactKind:               KubernetesServiceSchemaVersion,
			KubernetesIngressFactKind:               KubernetesIngressSchemaVersion,
			KubernetesNodeFactKind:                  KubernetesNodeSchemaVersion,
			KubernetesPersistentVolumeClaimFactKind: KubernetesPersistentVolumeClaimSchemaVersion,
			KubernetesPersistentVolumeFactKind:      KubernetesPersistentVolumeSchemaVersion,
			KubernetesConfigMapMetadataFactKind:     KubernetesConfigMapMetadataSchemaVersion,
			KubernetesSecretMetadataFactKind:        KubernetesSecretMetadataSchemaVersion,
			KubernetesNetworkPolicyFactKind:         KubernetesNetworkPolicySchemaVersion,
			KubernetesHPAFactKind:                   KubernetesHPASchemaVersion,
			KubernetesPDBFactKind:                   KubernetesPDBSchemaVersion,
			KubernetesExternalSecretFactKind:        KubernetesExternalSecretSchemaVersion,
			KubernetesGatewayRouteFactKind:          KubernetesGatewayRouteSchemaVersion,
			KubernetesGitOpsApplicationFactKind:     KubernetesGitOpsApplicationSchemaVersion,
			KubernetesPlatformResourceFactKind:      KubernetesPlatformResourceSchemaVersion,
		}
		if version != wantVersions[want] {
			t.Fatalf("KubernetesLiveSchemaVersion(%q) = %q, want %s", want, version, wantVersions[want])
		}
	}

	if _, ok := KubernetesLiveSchemaVersion("kubernetes_live.unknown"); ok {
		t.Fatalf("KubernetesLiveSchemaVersion(unknown) ok = true, want false")
	}

	gotKinds[0] = "mutated"
	freshKinds := KubernetesLiveFactKinds()
	if freshKinds[0] != KubernetesPodTemplateFactKind {
		t.Fatalf("KubernetesLiveFactKinds() returned mutable backing slice: %#v", freshKinds)
	}
}

func TestKubernetesLiveFamilyDeclarationProducerIsSatellite(t *testing.T) {
	t.Parallel()

	if got, want := len(KubernetesLiveFamilyDeclaration.Producers), 1; got != want {
		t.Fatalf("len(Producers) = %d, want %d", got, want)
	}
	producer := KubernetesLiveFamilyDeclaration.Producers[0]
	if producer.ID != "collector-kubernetes-live" {
		t.Fatalf("Producer.ID = %q, want collector-kubernetes-live", producer.ID)
	}
	if producer.Repository != "eshu-hq/eshu-collector-kubernetes-live" {
		t.Fatalf("Producer.Repository = %q, want eshu-hq/eshu-collector-kubernetes-live", producer.Repository)
	}
	if producer.Path != "." {
		t.Fatalf("Producer.Path = %q, want .", producer.Path)
	}
	if producer.PlannedRepository != "" {
		t.Fatalf("Producer.PlannedRepository = %q, want empty after satellite cutover", producer.PlannedRepository)
	}
	if producer.AuthorityMode != "core_issued_grant" {
		t.Fatalf("Producer.AuthorityMode = %q, want core_issued_grant", producer.AuthorityMode)
	}
}

func TestKubernetesPodTemplateSchemaVersionIsRC20Minor(t *testing.T) {
	t.Parallel()

	if KubernetesPodTemplateSchemaVersion != "1.4.0" {
		t.Fatalf("KubernetesPodTemplateSchemaVersion = %q, want 1.4.0 (factschema rc.20 additive fields)", KubernetesPodTemplateSchemaVersion)
	}
}

func TestKubernetesLiveFactKindValues(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		KubernetesPodTemplateFactKind:           "kubernetes_live.pod_template",
		KubernetesRelationshipFactKind:          "kubernetes_live.relationship",
		KubernetesWarningFactKind:               "kubernetes_live.warning",
		KubernetesNamespaceFactKind:             "kubernetes_live.namespace",
		KubernetesServiceFactKind:               "kubernetes_live.service",
		KubernetesIngressFactKind:               "kubernetes_live.ingress",
		KubernetesNodeFactKind:                  "kubernetes_live.node",
		KubernetesPersistentVolumeClaimFactKind: "kubernetes_live.persistent_volume_claim",
		KubernetesPersistentVolumeFactKind:      "kubernetes_live.persistent_volume",
		KubernetesConfigMapMetadataFactKind:     "kubernetes_live.config_map_metadata",
		KubernetesSecretMetadataFactKind:        "kubernetes_live.secret_metadata",
		KubernetesNetworkPolicyFactKind:         "kubernetes_live.network_policy",
		KubernetesHPAFactKind:                   "kubernetes_live.hpa",
		KubernetesPDBFactKind:                   "kubernetes_live.pdb",
		KubernetesExternalSecretFactKind:        "kubernetes_live.external_secret",
		KubernetesGatewayRouteFactKind:          "kubernetes_live.gateway_route",
		KubernetesGitOpsApplicationFactKind:     "kubernetes_live.gitops_application",
		KubernetesPlatformResourceFactKind:      "kubernetes_live.platform_resource",
	}
	for got, want := range cases {
		if got != want {
			t.Fatalf("fact kind value = %q, want %q", got, want)
		}
	}
}
