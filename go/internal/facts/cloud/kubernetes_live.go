// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// KubernetesPodTemplateFactKind identifies one pod-template-backed workload
	// identity observed live in a Kubernetes cluster. It carries container and
	// init-container image references, declared ports, environment variable key
	// names (never values), volume references, service account, and selector
	// metadata. It never carries secret values, ConfigMap data payloads, or
	// container logs.
	KubernetesPodTemplateFactKind = "kubernetes_live.pod_template"
	// KubernetesRelationshipFactKind identifies one directed relationship edge
	// observed between two live Kubernetes objects, such as owner references,
	// selector-derived workload-to-pod edges, or ingress-to-service edges. It
	// preserves selector ambiguity evidence rather than asserting exact
	// ownership; the reducer owns canonical edge admission.
	KubernetesRelationshipFactKind = "kubernetes_live.relationship"
	// KubernetesWarningFactKind identifies one non-fatal Kubernetes live
	// collection warning, such as a forbidden resource, partial list, skipped
	// secret, unsupported API, or ambiguous selector. A warning reports a
	// capability gap; it never asserts that a resource set is complete.
	KubernetesWarningFactKind = "kubernetes_live.warning"
	// KubernetesNamespaceFactKind identifies one live Kubernetes namespace
	// object's metadata-only evidence, keyed by (cluster_id, namespace). It
	// carries the namespace's labels only (never annotations, reserved for
	// #5444) so the reducer can decide, per namespace, whether a label
	// declares an alias-recognized environment (issue #5434). A namespace
	// with no alias-recognized label stays environment-unbound; this fact
	// kind never invents an environment.
	KubernetesNamespaceFactKind = "kubernetes_live.namespace"
	// KubernetesServiceFactKind identifies one live Kubernetes Service object's metadata-only evidence: type, cluster IP, ports, selector, and load-balancer ingress hostnames (issue #12230).
	KubernetesServiceFactKind = "kubernetes_live.service"
	// KubernetesIngressFactKind identifies one live Kubernetes Ingress object's metadata-only evidence: ingress class, hostnames, paths, load-balancer ingress hostnames, and TLS Secret names (never certificate material) (issue #12230).
	KubernetesIngressFactKind = "kubernetes_live.ingress"
	// KubernetesNodeFactKind identifies one live Kubernetes Node object's metadata-only evidence: provider id, instance type, zone, region, nodegroup, kubelet version, and readiness (issue #12230).
	KubernetesNodeFactKind = "kubernetes_live.node"
	// KubernetesPersistentVolumeClaimFactKind identifies one live Kubernetes PersistentVolumeClaim's metadata-only evidence: storage class, bound volume name, phase, and requested/capacity storage (issue #12230).
	KubernetesPersistentVolumeClaimFactKind = "kubernetes_live.persistent_volume_claim"
	// KubernetesPersistentVolumeFactKind identifies one live Kubernetes PersistentVolume's metadata-only evidence: storage class, phase, reclaim policy, claim reference, and CSI driver/volume handle (issue #12230).
	KubernetesPersistentVolumeFactKind = "kubernetes_live.persistent_volume"
	// KubernetesConfigMapMetadataFactKind identifies one live Kubernetes ConfigMap's metadata only: data and binary-data key names, never values (issue #12230).
	KubernetesConfigMapMetadataFactKind = "kubernetes_live.config_map_metadata"
	// KubernetesSecretMetadataFactKind identifies one Kubernetes Secret's metadata only (type, data key names, referencing objects), observed live or inferred from a reference; it never carries Secret values (issue #12230).
	KubernetesSecretMetadataFactKind = "kubernetes_live.secret_metadata" // #nosec G101 -- fact-kind identifier string, not a credential
	// KubernetesNetworkPolicyFactKind identifies one live Kubernetes NetworkPolicy's metadata-only evidence: pod selector, policy types, and rule counts (issue #12230).
	KubernetesNetworkPolicyFactKind = "kubernetes_live.network_policy"
	// KubernetesHPAFactKind identifies one live HorizontalPodAutoscaler's metadata-only evidence: scale target and replica bounds (issue #12230).
	KubernetesHPAFactKind = "kubernetes_live.hpa"
	// KubernetesPDBFactKind identifies one live PodDisruptionBudget's metadata-only evidence: selector, availability bounds, and health counts (issue #12230).
	KubernetesPDBFactKind = "kubernetes_live.pdb"
	// KubernetesExternalSecretFactKind identifies one live ExternalSecret or SecretProviderClass object's metadata-only evidence: store, provider, target Secret name, and remote reference keys (never values) (issue #12230).
	KubernetesExternalSecretFactKind = "kubernetes_live.external_secret" // #nosec G101 -- fact-kind identifier string, not a credential
	// KubernetesGatewayRouteFactKind identifies one live Gateway API route's metadata-only evidence: route kind, hostnames, parent and backend references (issue #12230).
	KubernetesGatewayRouteFactKind = "kubernetes_live.gateway_route"
	// KubernetesGitOpsApplicationFactKind identifies one live GitOps application object's (ArgoCD Application or Flux Kustomization/HelmRelease) metadata-only evidence: source repository, revision, sync and health status (issue #12230).
	KubernetesGitOpsApplicationFactKind = "kubernetes_live.gitops_application"
	// KubernetesPlatformResourceFactKind identifies one live platform-controller custom resource's (Argo CD AppProject, Crossplane Configuration/ProviderConfig or dynamic Claim/XR, Karpenter NodePool/EC2NodeClass, Grafana GrafanaDashboard/GrafanaFolder) metadata-only evidence (issue #12643).
	KubernetesPlatformResourceFactKind = "kubernetes_live.platform_resource"

	// KubernetesPodTemplateSchemaVersion is the first pod-template fact schema.
	// Bumped 1.0.0 -> 1.1.0 for the additive optional resolved_image_digest field
	// on PodTemplateContainer (issue #5432). Bumped 1.1.0 -> 1.2.0 for the
	// additive optional runtime-status fields (desired_replicas, ready_replicas,
	// available_replicas, pod_phase) on PodTemplate (issue #5431). Bumped 1.2.0
	// -> 1.3.0 for the additive optional annotations field on PodTemplate,
	// carrying the ArgoCD argocd.argoproj.io/tracking-id declared->live
	// identity signal (issue #5471 F2). Bumped 1.3.0 -> 1.4.0 for the additive
	// optional node_name, secret_refs, configmap_refs, pvc_refs,
	// security_context, restart_count, conditions, and per-container resource
	// and security-context summaries (eshu-sdk factschema v0.1.0-rc.20, issue
	// #12230).
	KubernetesPodTemplateSchemaVersion = "1.4.0"
	// KubernetesRelationshipSchemaVersion is the first relationship fact schema.
	KubernetesRelationshipSchemaVersion = "1.0.0"
	// KubernetesWarningSchemaVersion is the first warning fact schema.
	KubernetesWarningSchemaVersion = "1.0.0"
	// KubernetesNamespaceSchemaVersion is the first namespace fact schema
	// (issue #5434).
	KubernetesNamespaceSchemaVersion = "1.0.0"
	// KubernetesServiceSchemaVersion is the first kubernetes_live.service fact schema
	// (issue #12230).
	KubernetesServiceSchemaVersion = "1.0.0"
	// KubernetesIngressSchemaVersion is the first kubernetes_live.ingress fact schema
	// (issue #12230).
	KubernetesIngressSchemaVersion = "1.0.0"
	// KubernetesNodeSchemaVersion is the first kubernetes_live.node fact schema
	// (issue #12230).
	KubernetesNodeSchemaVersion = "1.0.0"
	// KubernetesPersistentVolumeClaimSchemaVersion is the first kubernetes_live.persistent_volume_claim fact schema
	// (issue #12230).
	KubernetesPersistentVolumeClaimSchemaVersion = "1.0.0"
	// KubernetesPersistentVolumeSchemaVersion is the first kubernetes_live.persistent_volume fact schema
	// (issue #12230).
	KubernetesPersistentVolumeSchemaVersion = "1.0.0"
	// KubernetesConfigMapMetadataSchemaVersion is the first kubernetes_live.config_map_metadata fact schema
	// (issue #12230).
	KubernetesConfigMapMetadataSchemaVersion = "1.0.0"
	// KubernetesSecretMetadataSchemaVersion is the first kubernetes_live.secret_metadata fact schema
	// (issue #12230).
	KubernetesSecretMetadataSchemaVersion = "1.0.0"
	// KubernetesNetworkPolicySchemaVersion is the first kubernetes_live.network_policy fact schema
	// (issue #12230).
	KubernetesNetworkPolicySchemaVersion = "1.0.0"
	// KubernetesHPASchemaVersion is the first kubernetes_live.hpa fact schema
	// (issue #12230).
	KubernetesHPASchemaVersion = "1.0.0"
	// KubernetesPDBSchemaVersion is the first kubernetes_live.pdb fact schema
	// (issue #12230).
	KubernetesPDBSchemaVersion = "1.0.0"
	// KubernetesExternalSecretSchemaVersion is the first kubernetes_live.external_secret fact schema
	// (issue #12230).
	KubernetesExternalSecretSchemaVersion = "1.0.0"
	// KubernetesGatewayRouteSchemaVersion is the first kubernetes_live.gateway_route fact schema
	// (issue #12230).
	KubernetesGatewayRouteSchemaVersion = "1.0.0"
	// KubernetesGitOpsApplicationSchemaVersion is the first kubernetes_live.gitops_application fact schema
	// (issue #12230).
	KubernetesGitOpsApplicationSchemaVersion = "1.0.0"
	// KubernetesPlatformResourceSchemaVersion is the first kubernetes_live.platform_resource fact schema
	// (issue #12643).
	KubernetesPlatformResourceSchemaVersion = "1.0.0"
)

var kubernetesLiveFactKinds = []string{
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

var kubernetesLiveSchemaVersions = map[string]string{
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

// KubernetesLiveFactKinds returns the accepted Kubernetes live fact kinds in
// their emission order. The returned slice is a copy; callers may mutate it
// without affecting the package-level registry.
func KubernetesLiveFactKinds() []string {
	return slices.Clone(kubernetesLiveFactKinds)
}

// KubernetesLiveSchemaVersion returns the schema version for a Kubernetes live
// fact kind. The boolean is false when the fact kind is not part of the
// Kubernetes live contract.
func KubernetesLiveSchemaVersion(factKind string) (string, bool) {
	version, ok := kubernetesLiveSchemaVersions[factKind]
	return version, ok
}

// KubernetesLiveFamilyDeclaration is the typed fact-family contract declaration for the
// kubernetes_live family (issue #6629). It is build-time metadata: the
// fact-kind-registry generator discovers it statically and derives
// the registry, shards, and catalog from it.
var KubernetesLiveFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "kubernetes_live",
	FactDir:                "go/internal/facts/cloud",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "kubernetes_correlation",
	ProjectionHook:         "kubernetes_correlation",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/kubernetes/correlations",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{Kind: "kubernetes_live.config_map_metadata", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.config_map_metadata.v1.schema.json"},
		{Kind: "kubernetes_live.external_secret", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.external_secret.v1.schema.json"},
		{Kind: "kubernetes_live.gateway_route", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.gateway_route.v1.schema.json"},
		{Kind: "kubernetes_live.gitops_application", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.gitops_application.v1.schema.json"},
		{Kind: "kubernetes_live.hpa", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.hpa.v1.schema.json"},
		{Kind: "kubernetes_live.ingress", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.ingress.v1.schema.json"},
		{Kind: "kubernetes_live.namespace", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.namespace.v1.schema.json"},
		{Kind: "kubernetes_live.network_policy", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.network_policy.v1.schema.json"},
		{Kind: "kubernetes_live.node", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.node.v1.schema.json"},
		{Kind: "kubernetes_live.pdb", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.pdb.v1.schema.json"},
		{Kind: "kubernetes_live.persistent_volume", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.persistent_volume.v1.schema.json"},
		{Kind: "kubernetes_live.persistent_volume_claim", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.persistent_volume_claim.v1.schema.json"},
		{Kind: "kubernetes_live.platform_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.platform_resource.v1.schema.json"},
		{Kind: "kubernetes_live.pod_template", SchemaVersion: "1.4.0", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.pod_template.v1.schema.json"},
		{Kind: "kubernetes_live.relationship", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.relationship.v1.schema.json"},
		{Kind: "kubernetes_live.secret_metadata", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.secret_metadata.v1.schema.json"},
		{Kind: "kubernetes_live.service", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.service.v1.schema.json"},
		{Kind: "kubernetes_live.warning", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/kubernetes_live.warning.v1.schema.json"},
	},
	Producers: []contract.Producer{
		{ID: "collector-kubernetes-live", Repository: "eshu-hq/eshu-collector-kubernetes-live", Path: ".", PlannedRepository: "", AuthorityMode: "core_issued_grant", Kinds: []string{"kubernetes_live.config_map_metadata", "kubernetes_live.external_secret", "kubernetes_live.gateway_route", "kubernetes_live.gitops_application", "kubernetes_live.hpa", "kubernetes_live.ingress", "kubernetes_live.namespace", "kubernetes_live.network_policy", "kubernetes_live.node", "kubernetes_live.pdb", "kubernetes_live.persistent_volume", "kubernetes_live.persistent_volume_claim", "kubernetes_live.platform_resource", "kubernetes_live.pod_template", "kubernetes_live.relationship", "kubernetes_live.secret_metadata", "kubernetes_live.service", "kubernetes_live.warning"}},
	},
})
