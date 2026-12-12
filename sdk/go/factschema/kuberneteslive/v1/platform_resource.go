// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed family enum members for PlatformResource.Family. The JSON Schema
// constrains the field to exactly these four platform controller families.
const (
	// PlatformResourceFamilyArgoCD identifies an Argo CD platform resource
	// (for example AppProject).
	PlatformResourceFamilyArgoCD = "argocd"
	// PlatformResourceFamilyCrossplane identifies a Crossplane platform
	// resource (Configuration, ProviderConfig, or a dynamic Claim/XR).
	PlatformResourceFamilyCrossplane = "crossplane"
	// PlatformResourceFamilyKarpenter identifies a Karpenter platform resource
	// (NodePool or EC2NodeClass).
	PlatformResourceFamilyKarpenter = "karpenter"
	// PlatformResourceFamilyGrafana identifies a Grafana Operator platform
	// resource (GrafanaDashboard or GrafanaFolder).
	PlatformResourceFamilyGrafana = "grafana"
)

// PlatformResource is the schema-version-1 typed payload for the
// "kubernetes_live.platform_resource" fact kind: one live platform-controller
// custom resource (Argo CD AppProject, Crossplane Configuration/ProviderConfig
// or dynamic Claim/XR, Karpenter NodePool/EC2NodeClass, or Grafana
// GrafanaDashboard/GrafanaFolder).
//
// It is metadata-only and strictly typed: no untyped map[string]any, no raw
// spec blobs, no Secret values, no Grafana dashboard JSON/content, and no
// condition messages. ObjectID, GroupVersionResource, Family, and Kind are
// required.
type PlatformResource struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// GroupVersionResource is the object's "group/version/resource" label.
	// Required.
	GroupVersionResource string `json:"group_version_resource"`

	// Family is the closed platform-controller family enum: "argocd",
	// "crossplane", "karpenter", or "grafana". Required.
	Family string `json:"family" jsonschema:"enum=argocd,enum=crossplane,enum=karpenter,enum=grafana"`

	// Kind is the Kubernetes resource Kind (validated string). For the seven
	// static platform GVRs the reducer derives the authoritative Kind from
	// GroupVersionResource; for dynamic Crossplane Claim/XR resources the
	// reducer validates and projects this Kind. Required.
	Kind string `json:"kind"`

	// Name is the object's metadata.name. Optional.
	Name *string `json:"name,omitempty"`

	// Namespace is the object's metadata.namespace (absent for cluster-scoped
	// objects). Optional.
	Namespace *string `json:"namespace,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// Labels are the object's metadata labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// Conditions are metadata-only status condition summaries (type, status,
	// and reason only — never the free-text message). Optional.
	Conditions []ObjectConditionSummary `json:"conditions,omitempty"`

	// ArgoCD holds typed metadata summary fields for Argo CD AppProject
	// resources. Optional.
	ArgoCD *PlatformResourceArgoCDSummary `json:"argocd,omitempty"`

	// Crossplane holds typed metadata summary fields for Crossplane
	// Configuration, ProviderConfig, and dynamic Claim/XR resources. Optional.
	Crossplane *PlatformResourceCrossplaneSummary `json:"crossplane,omitempty"`

	// Karpenter holds typed metadata summary fields for Karpenter NodePool and
	// EC2NodeClass resources. Optional.
	Karpenter *PlatformResourceKarpenterSummary `json:"karpenter,omitempty"`

	// Grafana holds typed metadata summary fields for GrafanaDashboard and
	// GrafanaFolder resources (never spec.json or spec.content). Optional.
	Grafana *PlatformResourceGrafanaSummary `json:"grafana,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// PlatformResourceArgoCDSummary carries metadata-only fields for an Argo CD
// AppProject. Every field is optional.
type PlatformResourceArgoCDSummary struct {
	// Description is short optional project description metadata. Optional.
	Description *string `json:"description,omitempty"`

	// SourceRepos are redacted source repository URLs or glob patterns.
	// Optional.
	SourceRepos []string `json:"source_repos,omitempty"`

	// DestinationCount is the number of declared destination entries. Optional.
	DestinationCount *int32 `json:"destination_count,omitempty"`

	// RoleCount is the number of declared RBAC roles on the project. Optional.
	RoleCount *int32 `json:"role_count,omitempty"`

	// ClusterResourceWhitelistCount is the number of entries in
	// spec.clusterResourceWhitelist. Optional.
	ClusterResourceWhitelistCount *int32 `json:"cluster_resource_whitelist_count,omitempty"`
}

// PlatformResourceCrossplaneSummary carries metadata-only fields for a
// Crossplane Configuration, ProviderConfig, or dynamic Claim/XR. Secret
// references carry object names only — never values. Every field is optional.
type PlatformResourceCrossplaneSummary struct {
	// PackageRef is the OCI package reference for a Crossplane Configuration.
	// Optional.
	PackageRef *string `json:"package_ref,omitempty"`

	// DependsOnRefs are package dependency references declared by a
	// Configuration. Optional.
	DependsOnRefs []string `json:"depends_on_refs,omitempty"`

	// ProviderRefName is the referenced ProviderConfig name. Optional.
	ProviderRefName *string `json:"provider_ref_name,omitempty"`

	// CredentialSecretName is the NAME of the Kubernetes Secret referenced by
	// a ProviderConfig — never the Secret value. Optional.
	CredentialSecretName *string `json:"credential_secret_name,omitempty"`

	// ClaimRefName is the metadata.name of a composite resource's bound Claim.
	// Optional.
	ClaimRefName *string `json:"claim_ref_name,omitempty"`

	// CompositeRefName is the metadata.name of a Claim's bound composite
	// resource (XR). Optional.
	CompositeRefName *string `json:"composite_ref_name,omitempty"`
}

// PlatformResourceKarpenterSummary carries metadata-only fields for a
// Karpenter NodePool or EC2NodeClass. Every field is optional.
type PlatformResourceKarpenterSummary struct {
	// NodeClassRef is the referenced NodeClass name from a NodePool. Optional.
	NodeClassRef *string `json:"node_class_ref,omitempty"`

	// AMISelectorAlias is the AMI selector alias on an EC2NodeClass. Optional.
	AMISelectorAlias *string `json:"ami_selector_alias,omitempty"`

	// RoleName is the IAM role name referenced by an EC2NodeClass. Optional.
	RoleName *string `json:"role_name,omitempty"`

	// RequirementKeys are the node selector requirement key names on a
	// NodePool. Optional.
	RequirementKeys []string `json:"requirement_keys,omitempty"`

	// LimitKeys are the resource limit key names (for example "cpu", "memory")
	// on a NodePool. Optional.
	LimitKeys []string `json:"limit_keys,omitempty"`

	// DisruptionPolicy is the disruption consolidation policy string on a
	// NodePool. Optional.
	DisruptionPolicy *string `json:"disruption_policy,omitempty"`
}

// PlatformResourceGrafanaSummary carries metadata-only fields for a
// GrafanaDashboard or GrafanaFolder. It never carries spec.json or
// spec.content. Every field is optional.
type PlatformResourceGrafanaSummary struct {
	// DashboardUID is the Grafana dashboard UID metadata. Optional.
	DashboardUID *string `json:"dashboard_uid,omitempty"`

	// FolderRef is the referenced Grafana folder identifier or title ref.
	// Optional.
	FolderRef *string `json:"folder_ref,omitempty"`

	// InstanceSelectorLabels are the label-selector matchLabels targeting a
	// Grafana instance. Optional.
	InstanceSelectorLabels map[string]string `json:"instance_selector_labels,omitempty"`
}
