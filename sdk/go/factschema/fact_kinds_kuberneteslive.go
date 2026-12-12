// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// The eshu-sdk#108 kubernetes_live fact-kind strings are DOTTED, matching the
// existing kubernetes_live family in fact_kinds.go. Each value is the exact
// wire kind the Kubernetes live collector emits and the reducer admits; the
// core drift lock (TestFactSchemaKindsMatchWireFactKinds) asserts byte
// equality once core declares the matching facts.*FactKind constants.
const (
	// FactKindKubernetesLiveService is the "kubernetes_live.service" fact kind:
	// a live Service.
	FactKindKubernetesLiveService = "kubernetes_live.service"
	// FactKindKubernetesLiveIngress is the "kubernetes_live.ingress" fact kind:
	// a live Ingress.
	FactKindKubernetesLiveIngress = "kubernetes_live.ingress"
	// FactKindKubernetesLiveNode is the "kubernetes_live.node" fact kind:
	// a live Node.
	FactKindKubernetesLiveNode = "kubernetes_live.node"
	// FactKindKubernetesLivePersistentVolumeClaim is the "kubernetes_live.persistent_volume_claim" fact kind:
	// a live PersistentVolumeClaim.
	FactKindKubernetesLivePersistentVolumeClaim = "kubernetes_live.persistent_volume_claim"
	// FactKindKubernetesLivePersistentVolume is the "kubernetes_live.persistent_volume" fact kind:
	// a live PersistentVolume.
	FactKindKubernetesLivePersistentVolume = "kubernetes_live.persistent_volume"
	// FactKindKubernetesLiveConfigMapMetadata is the "kubernetes_live.config_map_metadata" fact kind:
	// a live ConfigMap's metadata (data key names only).
	FactKindKubernetesLiveConfigMapMetadata = "kubernetes_live.config_map_metadata"
	// FactKindKubernetesLiveSecretMetadata is the "kubernetes_live.secret_metadata" fact kind:
	// a Secret's metadata (never data values).
	FactKindKubernetesLiveSecretMetadata = "kubernetes_live.secret_metadata"
	// FactKindKubernetesLiveNetworkPolicy is the "kubernetes_live.network_policy" fact kind:
	// a live NetworkPolicy.
	FactKindKubernetesLiveNetworkPolicy = "kubernetes_live.network_policy"
	// FactKindKubernetesLiveHPA is the "kubernetes_live.hpa" fact kind:
	// a live HorizontalPodAutoscaler.
	FactKindKubernetesLiveHPA = "kubernetes_live.hpa"
	// FactKindKubernetesLivePDB is the "kubernetes_live.pdb" fact kind:
	// a live PodDisruptionBudget.
	FactKindKubernetesLivePDB = "kubernetes_live.pdb"
	// FactKindKubernetesLiveExternalSecret is the "kubernetes_live.external_secret" fact kind:
	// a live external-secret binding.
	FactKindKubernetesLiveExternalSecret = "kubernetes_live.external_secret"
	// FactKindKubernetesLiveGatewayRoute is the "kubernetes_live.gateway_route" fact kind:
	// a live Gateway API route.
	FactKindKubernetesLiveGatewayRoute = "kubernetes_live.gateway_route"
	// FactKindKubernetesLiveGitOpsApplication is the "kubernetes_live.gitops_application" fact kind:
	// a live GitOps controller application.
	FactKindKubernetesLiveGitOpsApplication = "kubernetes_live.gitops_application"
	// FactKindKubernetesLivePlatformResource is the "kubernetes_live.platform_resource" fact kind:
	// a live platform-controller custom resource (Argo CD, Crossplane, Karpenter, or Grafana).
	FactKindKubernetesLivePlatformResource = "kubernetes_live.platform_resource"
)
