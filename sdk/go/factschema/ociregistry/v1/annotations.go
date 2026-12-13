// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Standard OCI image-spec annotation keys
// (https://github.com/opencontainers/image-spec/blob/main/annotations.md)
// that carry build and base-image provenance. The structured provenance fields
// on ImageManifest, ImageIndex, and PlatformManifest mirror these keys, so a
// consumer can read provenance without parsing the annotations map.
const (
	// AnnotationCreated is the build date and time (RFC 3339).
	AnnotationCreated = "org.opencontainers.image.created"
	// AnnotationSource is the URL of the source code the image was built
	// from.
	AnnotationSource = "org.opencontainers.image.source"
	// AnnotationRevision is the source control revision the image was built
	// from.
	AnnotationRevision = "org.opencontainers.image.revision"
	// AnnotationLicenses is the SPDX license expression for the image
	// contents.
	AnnotationLicenses = "org.opencontainers.image.licenses"
	// AnnotationVendor is the distributing entity, organization, or
	// individual.
	AnnotationVendor = "org.opencontainers.image.vendor"
	// AnnotationBaseName is the reference of the image's base image.
	AnnotationBaseName = "org.opencontainers.image.base.name"
	// AnnotationBaseDigest is the digest of the image's base image.
	AnnotationBaseDigest = "org.opencontainers.image.base.digest"
)

// ProvenanceAnnotationKeys lists the provenance annotation keys above, in a
// fixed order. Collectors may use it as the allowlist for the annotations
// maps on ImageManifest, ImageIndex, and ImageDescriptor: those maps must hold
// only redaction-safe metadata, never credentials or arbitrary label values.
var ProvenanceAnnotationKeys = []string{
	AnnotationCreated,
	AnnotationSource,
	AnnotationRevision,
	AnnotationLicenses,
	AnnotationVendor,
	AnnotationBaseName,
	AnnotationBaseDigest,
}
