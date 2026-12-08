// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Producer values for ExternalSecret.SourceKind. The field stays an open
// string for readers: an unknown value is kept, not rejected.
const (
	// ExternalSecretSourceKindExternalSecret marks an External Secrets
	// Operator ExternalSecret object.
	ExternalSecretSourceKindExternalSecret = "ExternalSecret"
	// ExternalSecretSourceKindSecretProviderClass marks a Secrets Store CSI
	// driver SecretProviderClass object.
	ExternalSecretSourceKindSecretProviderClass = "SecretProviderClass"
)

// ExternalSecret is the schema-version-1 typed payload for the
// "kubernetes_live.external_secret" fact kind: one live external-secret
// binding (an External Secrets Operator ExternalSecret or a Secrets Store CSI
// SecretProviderClass) that maps remote secret-store keys onto a Kubernetes
// Secret. It records the store, provider, remote key REFERENCES, and target
// Secret NAME — never a fetched secret value. ObjectID is the sole required
// field.
type ExternalSecret struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the object's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the object's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// SourceKind is ExternalSecretSourceKindExternalSecret or
	// ExternalSecretSourceKindSecretProviderClass. Optional.
	SourceKind *string `json:"source_kind,omitempty"`

	// TargetSecretName is the NAME of the Kubernetes Secret the binding
	// writes. Optional.
	TargetSecretName *string `json:"target_secret_name,omitempty"`

	// StoreName is the referenced SecretStore or ClusterSecretStore name.
	// Optional.
	StoreName *string `json:"store_name,omitempty"`

	// StoreKind is SecretStore or ClusterSecretStore. Optional.
	StoreKind *string `json:"store_kind,omitempty"`

	// Provider is the backing secret-store provider (for example "aws",
	// "vault", "gcp", or "azure"). Optional.
	Provider *string `json:"provider,omitempty"`

	// RemoteRefs are the remote key references the binding pulls. Optional.
	RemoteRefs []ExternalSecretRemoteRef `json:"remote_refs,omitempty"`

	// RefreshInterval is .spec.refreshInterval as a duration string (for
	// example "1h"). Optional.
	RefreshInterval *string `json:"refresh_interval,omitempty"`

	// SyncStatus is the controller's reported sync reason or Ready status
	// (for example "SecretSynced"). Optional.
	SyncStatus *string `json:"sync_status,omitempty"`

	// Labels are the object's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// remote key references). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// ExternalSecretRemoteRef is one remote key reference: where a value comes
// from in the secret store and which Kubernetes Secret key it lands in. It
// carries key NAMES and paths only, never the value. Every field is optional.
type ExternalSecretRemoteRef struct {
	// RemoteKey is the secret-store key or path (for example
	// "prod/checkout/db"). Optional.
	RemoteKey *string `json:"remote_key,omitempty"`

	// Property is the JSON property selected inside the remote value, when
	// any. Optional.
	Property *string `json:"property,omitempty"`

	// SecretKey is the key NAME written in the target Kubernetes Secret.
	// Optional.
	SecretKey *string `json:"secret_key,omitempty"`

	// Version is the remote version selector (for example "AWSCURRENT").
	// Optional.
	Version *string `json:"version,omitempty"`
}
