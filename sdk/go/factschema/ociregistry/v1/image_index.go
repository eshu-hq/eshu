// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ImageIndex is the schema-version-1 typed payload for the
// "oci_registry.image_index" fact kind (Contract System v1 §3.1,
// docs/internal/design/contract-system-v1.md).
//
// Required identity fields are RepositoryID and Digest, for the same reason as
// ImageManifest: the descriptor UID folds both. DescriptorID stays optional
// (synthesized from RepositoryID and Digest when absent). Manifests,
// MediaType, SizeBytes, ArtifactType, and CorrelationAnchors are optional
// common properties.
type ImageIndex struct {
	// RepositoryID is the owning repository identity. Required.
	RepositoryID string `json:"repository_id"`

	// Digest is the index's content digest. Required.
	Digest string `json:"digest"`

	// DescriptorID is the collector-resolved descriptor UID, when supplied.
	// Optional: synthesized from (RepositoryID, Digest) when absent.
	DescriptorID *string `json:"descriptor_id,omitempty"`

	// MediaType is the index's OCI media type. Optional.
	MediaType *string `json:"media_type,omitempty"`

	// SizeBytes is the index's content size in bytes. Optional pointer so nil
	// stays distinct from an observed zero.
	SizeBytes *int64 `json:"size_bytes,omitempty"`

	// ArtifactType is the index's OCI artifact type, when observed. Optional.
	ArtifactType *string `json:"artifact_type,omitempty"`

	// Manifests are the index's child manifest descriptors. Optional: the
	// projector collects Manifests[].Digest for the index row's manifest
	// digests.
	Manifests []Descriptor `json:"manifests,omitempty"`

	// CorrelationAnchors are the redaction-safe anchors the collector published.
	// Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`

	// CollectorInstanceID is the emitting collector instance's boundary id.
	// Optional control-plane metadata.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// The fields below were added by eshu-sdk#110. All are optional, so a
	// payload from an older collector still decodes. The provenance fields
	// mirror the index's own annotations; per-platform provenance lives on
	// PlatformManifests.

	// Annotations are the index's top-level annotations, limited by the
	// collector to redaction-safe metadata (see ProvenanceAnnotationKeys).
	// Optional.
	Annotations map[string]string `json:"annotations,omitempty"`

	// Subject is the index's OCI subject descriptor, when set. Optional.
	Subject *Descriptor `json:"subject,omitempty"`

	// Created is the index build timestamp from AnnotationCreated (RFC
	// 3339). Optional.
	Created *string `json:"created,omitempty"`

	// Licenses is the SPDX license expression from AnnotationLicenses.
	// Optional.
	Licenses *string `json:"licenses,omitempty"`

	// Vendor is the distributing entity from AnnotationVendor. Optional.
	Vendor *string `json:"vendor,omitempty"`

	// BaseImageName is the base image reference from AnnotationBaseName.
	// Optional.
	BaseImageName *string `json:"base_image_name,omitempty"`

	// BaseImageDigest is the base image digest from AnnotationBaseDigest.
	// Optional.
	BaseImageDigest *string `json:"base_image_digest,omitempty"`

	// SourceRepository is the source code URL from AnnotationSource.
	// Optional.
	SourceRepository *string `json:"source_repository,omitempty"`

	// SourceRevision is the source revision from AnnotationRevision.
	// Optional.
	SourceRevision *string `json:"source_revision,omitempty"`

	// PlatformManifests summarize each child platform manifest of a
	// multi-arch index: its platform plus the source and base-image
	// provenance the collector read from that child. Optional; Manifests
	// stays the authoritative child descriptor list.
	PlatformManifests []PlatformManifest `json:"platform_manifests,omitempty"`
}

// PlatformManifest summarizes one child platform manifest of an image index
// (eshu-sdk#110). It is a nested shape, not a fact kind. Every field is
// optional: a collector that could not fetch a child manifest still reports
// the platform selector it read from the index.
type PlatformManifest struct {
	// Digest is the child manifest's content digest. Optional.
	Digest *string `json:"digest,omitempty"`

	// MediaType is the child manifest's OCI media type. Optional.
	MediaType *string `json:"media_type,omitempty"`

	// OS is the child's operating system (for example "linux"). Optional.
	OS *string `json:"os,omitempty"`

	// Architecture is the child's CPU architecture (for example "amd64").
	// Optional.
	Architecture *string `json:"architecture,omitempty"`

	// Variant is the child's CPU variant (for example "v8"). Optional.
	Variant *string `json:"variant,omitempty"`

	// OSVersion is the child's operating system version, set for Windows
	// images. Optional.
	OSVersion *string `json:"os_version,omitempty"`

	// ConfigDigest is the child manifest's config descriptor digest.
	// Optional.
	ConfigDigest *string `json:"config_digest,omitempty"`

	// Created is the child image build timestamp (RFC 3339). Optional.
	Created *string `json:"created,omitempty"`

	// BaseImageName is the child's base image reference. Optional.
	BaseImageName *string `json:"base_image_name,omitempty"`

	// BaseImageDigest is the child's base image digest. Optional.
	BaseImageDigest *string `json:"base_image_digest,omitempty"`

	// SourceRepository is the child's source code URL. Optional.
	SourceRepository *string `json:"source_repository,omitempty"`

	// SourceRevision is the child's source revision. Optional.
	SourceRevision *string `json:"source_revision,omitempty"`
}
