// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// PersistentVolumeClaim is the schema-version-1 typed payload for the
// "kubernetes_live.persistent_volume_claim" fact kind: one live core/v1
// PersistentVolumeClaim's binding and size metadata. ObjectID is the sole
// required field. Storage sizes are Kubernetes quantity strings (for example
// "10Gi"), not parsed numbers.
type PersistentVolumeClaim struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the claim's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the claim's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// StorageClass is .spec.storageClassName. Optional.
	StorageClass *string `json:"storage_class,omitempty"`

	// VolumeName is .spec.volumeName, the bound PersistentVolume's name.
	// Optional.
	VolumeName *string `json:"volume_name,omitempty"`

	// Phase is .status.phase: Pending, Bound, or Lost. Optional.
	Phase *string `json:"phase,omitempty"`

	// AccessModes are .spec.accessModes (for example ReadWriteOnce).
	// Optional.
	AccessModes []string `json:"access_modes,omitempty"`

	// RequestedStorage is .spec.resources.requests.storage. Optional.
	RequestedStorage *string `json:"requested_storage,omitempty"`

	// CapacityStorage is .status.capacity.storage. Optional.
	CapacityStorage *string `json:"capacity_storage,omitempty"`

	// Labels are the claim's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// PersistentVolume is the schema-version-1 typed payload for the
// "kubernetes_live.persistent_volume" fact kind: one live core/v1
// PersistentVolume's binding, reclaim, and backing-volume metadata. A
// PersistentVolume is cluster-scoped, so it has no namespace field; the bound
// claim's namespace is ClaimNamespace. ObjectID is the sole required field.
type PersistentVolume struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Name is the volume's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// StorageClass is .spec.storageClassName. Optional.
	StorageClass *string `json:"storage_class,omitempty"`

	// Phase is .status.phase: Pending, Available, Bound, Released, or Failed.
	// Optional.
	Phase *string `json:"phase,omitempty"`

	// ReclaimPolicy is .spec.persistentVolumeReclaimPolicy: Retain, Delete,
	// or Recycle. Optional.
	ReclaimPolicy *string `json:"reclaim_policy,omitempty"`

	// CapacityStorage is .spec.capacity.storage. Optional.
	CapacityStorage *string `json:"capacity_storage,omitempty"`

	// AccessModes are .spec.accessModes. Optional.
	AccessModes []string `json:"access_modes,omitempty"`

	// ClaimNamespace is .spec.claimRef.namespace. Optional.
	ClaimNamespace *string `json:"claim_namespace,omitempty"`

	// ClaimName is .spec.claimRef.name. Optional.
	ClaimName *string `json:"claim_name,omitempty"`

	// CSIDriver is .spec.csi.driver (for example "ebs.csi.aws.com").
	// Optional.
	CSIDriver *string `json:"csi_driver,omitempty"`

	// CSIVolumeHandle is .spec.csi.volumeHandle, the backing cloud volume id
	// and the cloud-volume join key. Optional.
	CSIVolumeHandle *string `json:"csi_volume_handle,omitempty"`

	// Labels are the volume's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// the CSI volume handle). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
