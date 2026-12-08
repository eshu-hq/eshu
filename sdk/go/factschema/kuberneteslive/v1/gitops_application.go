// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// GitOpsApplication is the schema-version-1 typed payload for the
// "kubernetes_live.gitops_application" fact kind: one live GitOps controller
// application object (an Argo CD Application or a Flux Kustomization or
// HelmRelease) with its source, revisions, sync and health status, and
// destination. It is the live side of the declared-to-live binding. ObjectID
// is the sole required field.
type GitOpsApplication struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the application object's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the application object's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// ControllerKind names the GitOps controller (for example "argocd" or
	// "flux"). Optional.
	ControllerKind *string `json:"controller_kind,omitempty"`

	// RepoURL is the source repository or Helm repository URL. Optional.
	RepoURL *string `json:"repo_url,omitempty"`

	// Path is the source path inside the repository. Optional.
	Path *string `json:"path,omitempty"`

	// Chart is the Helm chart name for a chart source. Optional.
	Chart *string `json:"chart,omitempty"`

	// TargetRevision is the declared source revision (branch, tag, or
	// semver range). Optional.
	TargetRevision *string `json:"target_revision,omitempty"`

	// SyncedRevision is the OBSERVED revision last synced (a commit SHA or
	// chart version). Optional.
	SyncedRevision *string `json:"synced_revision,omitempty"`

	// SyncStatus is the controller's sync status (for example "Synced" or
	// "OutOfSync"). Optional.
	SyncStatus *string `json:"sync_status,omitempty"`

	// HealthStatus is the controller's health status (for example
	// "Healthy"). Optional.
	HealthStatus *string `json:"health_status,omitempty"`

	// DestinationServer is the destination cluster API server URL. Optional.
	DestinationServer *string `json:"destination_server,omitempty"`

	// DestinationNamespace is the destination namespace. Optional.
	DestinationNamespace *string `json:"destination_namespace,omitempty"`

	// TrackingID is the controller's resource tracking id, matching the
	// argocd.argoproj.io/tracking-id annotation on managed objects. Optional.
	TrackingID *string `json:"tracking_id,omitempty"`

	// Project is the Argo CD project (or the Flux equivalent). Optional.
	Project *string `json:"project,omitempty"`

	// Labels are the application object's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// tracking id). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
