// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed observation_source members for SecretMetadata.ObservationSource. The
// schema constrains the field to exactly these values.
const (
	// SecretObservationSourceInferredRef marks a Secret known only because a
	// live object references it by name (a pod volume, envFrom, an Ingress
	// TLS block). The collector never read the Secret object itself, so only
	// identity and ReferencedByObjectIDs are meaningful.
	SecretObservationSourceInferredRef = "inferred_ref"
	// SecretObservationSourceLiveMetadata marks a Secret whose object
	// metadata (type, data key NAMES, immutable flag, labels) the collector
	// read from the API server. Data values are never read or emitted.
	SecretObservationSourceLiveMetadata = "live_metadata"
)

// ConfigMapMetadata is the schema-version-1 typed payload for the
// "kubernetes_live.config_map_metadata" fact kind: one live core/v1
// ConfigMap's metadata only. It carries data key NAMES and never data values;
// the struct has no field that could hold one, by construction. ObjectID is
// the sole required field.
type ConfigMapMetadata struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the ConfigMap's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the ConfigMap's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// DataKeys are the NAMES of the .data entries. Values are never
	// collected. Optional.
	DataKeys []string `json:"data_keys,omitempty"`

	// BinaryDataKeys are the NAMES of the .binaryData entries. Values are
	// never collected. Optional.
	BinaryDataKeys []string `json:"binary_data_keys,omitempty"`

	// Immutable is .immutable. Optional.
	Immutable *bool `json:"immutable,omitempty"`

	// Labels are the ConfigMap's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// SecretMetadata is the schema-version-1 typed payload for the
// "kubernetes_live.secret_metadata" fact kind: one Kubernetes Secret's
// metadata, either read live or inferred from a reference. It never carries a
// Secret data value; the struct has no field that could hold one, by
// construction.
//
// ObjectID and ObservationSource are required. ObservationSource tells a
// reader whether the metadata fields were observed (live_metadata) or whether
// only the reference is known (inferred_ref), so an absent SecretType or
// DataKeys on an inferred row is not mistaken for "observed empty."
type SecretMetadata struct {
	// ObjectID is the collector-derived stable identity for the Secret.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the Secret's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the Secret's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid; absent for an inferred_ref
	// row. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// ObservationSource is SecretObservationSourceInferredRef or
	// SecretObservationSourceLiveMetadata. Required; the JSON Schema
	// constrains it to those two values.
	ObservationSource string `json:"observation_source" jsonschema:"enum=inferred_ref,enum=live_metadata"`

	// SecretType is .type (for example "Opaque" or "kubernetes.io/tls").
	// Optional.
	SecretType *string `json:"secret_type,omitempty"`

	// DataKeys are the NAMES of the .data entries. Values are never read or
	// emitted. Optional.
	DataKeys []string `json:"data_keys,omitempty"`

	// ReferencedByObjectIDs are the object ids of live objects that reference
	// this Secret by name. Optional.
	ReferencedByObjectIDs []string `json:"referenced_by_object_ids,omitempty"`

	// Immutable is .immutable. Optional.
	Immutable *bool `json:"immutable,omitempty"`

	// Labels are the Secret's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
