// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	sdkregistry "github.com/eshu-hq/eshu-sdk/registry"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	indexAPIVersion = sdkregistry.IndexAPIVersion
	indexKind       = sdkregistry.IndexKind

	// ChannelExperimental marks an indexed package that is not trusted
	// automatically and has only basic metadata review.
	ChannelExperimental = sdkregistry.ChannelExperimental
	// ChannelCommunityMaintained marks a reviewed package maintained outside
	// the Eshu core project.
	ChannelCommunityMaintained = sdkregistry.ChannelCommunityMaintained
	// ChannelVerified marks a package whose metadata, proof, and provenance
	// posture passed maintainer review.
	ChannelVerified = sdkregistry.ChannelVerified
	// ChannelFirstParty marks a package built and released by the Eshu project.
	ChannelFirstParty = sdkregistry.ChannelFirstParty

	// PublicationStatusDraft records local readiness without external
	// marketplace publication.
	PublicationStatusDraft = sdkregistry.PublicationStatusDraft
	// PublicationStatusPublished records a package with reviewed publishable
	// metadata.
	PublicationStatusPublished = sdkregistry.PublicationStatusPublished
	// SignatureStatusPending records missing or deferred signature proof.
	SignatureStatusPending = sdkregistry.SignatureStatusPending
	// SignatureStatusSigned records reviewed signature evidence.
	SignatureStatusSigned = sdkregistry.SignatureStatusSigned
	// ProvenanceStatusPending records missing or deferred provenance proof.
	ProvenanceStatusPending = sdkregistry.ProvenanceStatusPending
	// ProvenanceStatusVerified records reviewed provenance evidence.
	ProvenanceStatusVerified = sdkregistry.ProvenanceStatusVerified
	// PolicyResultMissingProof records a badge that is not installable because
	// publication proof is incomplete.
	PolicyResultMissingProof = sdkregistry.PolicyResultMissingProof
	// PolicyResultInstallable records a badge whose reviewed policy result
	// permits installation.
	PolicyResultInstallable = sdkregistry.PolicyResultInstallable
	// PolicyResultRevoked records a badge for a revoked entry that cannot be
	// installed.
	PolicyResultRevoked = sdkregistry.PolicyResultRevoked
)

// IssueCode is a stable verifier failure class.
type IssueCode = sdkregistry.IssueCode

const (
	// IssueMissingMetadata reports a required index or entry field is missing.
	IssueMissingMetadata = sdkregistry.IssueMissingMetadata
	// IssueDuplicateComponentID reports two index entries claim the same
	// component ID.
	IssueDuplicateComponentID = sdkregistry.IssueDuplicateComponentID
	// IssueDuplicateFactKind reports two entries claim the same emitted fact
	// kind.
	IssueDuplicateFactKind = sdkregistry.IssueDuplicateFactKind
	// IssueMalformedDigest reports a digest field is present but malformed.
	IssueMalformedDigest = sdkregistry.IssueMalformedDigest
	// IssueMutableArtifactTag reports an artifact reference lacks a digest pin.
	IssueMutableArtifactTag = sdkregistry.IssueMutableArtifactTag
	// IssueUnsupportedChannel reports a lifecycle channel outside the v1 set.
	IssueUnsupportedChannel = sdkregistry.IssueUnsupportedChannel
	// IssueMissingReviewLink reports an index entry without a maintainer review
	// link.
	IssueMissingReviewLink = sdkregistry.IssueMissingReviewLink
	// IssueRevokedInstallable reports a revoked entry that is still marked
	// installable.
	IssueRevokedInstallable = sdkregistry.IssueRevokedInstallable
	// IssueUnsupportedFactKind reports a core-owned, non-namespaced, or
	// non-canonical fact-kind claim.
	IssueUnsupportedFactKind = sdkregistry.IssueUnsupportedFactKind
	// IssueUnsupportedSchemaVersion reports an invalid fact schema version.
	IssueUnsupportedSchemaVersion = sdkregistry.IssueUnsupportedSchemaVersion
	// IssueUnsupportedSourceConfidence reports a source-confidence value that
	// optional components cannot emit.
	IssueUnsupportedSourceConfidence = sdkregistry.IssueUnsupportedSourceConfidence
	// IssueMissingConsumerContract reports an entry without a reducer/query
	// consumer contract for declared facts.
	IssueMissingConsumerContract = sdkregistry.IssueMissingConsumerContract
	// IssueMissingProvenanceSignature reports an entry that requires provenance
	// but does not point at signature evidence.
	IssueMissingProvenanceSignature = sdkregistry.IssueMissingProvenanceSignature
	// IssueMissingConformanceProof reports an entry without a conformance proof
	// artifact.
	IssueMissingConformanceProof = sdkregistry.IssueMissingConformanceProof
	// IssueFailedConformanceProof reports a conformance proof whose status is
	// not accepted for publication metadata.
	IssueFailedConformanceProof = sdkregistry.IssueFailedConformanceProof
	// IssueMissingCompatibilityBadge reports an entry without complete badge
	// metadata for marketplace readiness.
	IssueMissingCompatibilityBadge = sdkregistry.IssueMissingCompatibilityBadge
	// IssueUnsupportedPublicationStatus reports a publication status outside
	// the v1 index vocabulary.
	IssueUnsupportedPublicationStatus = sdkregistry.IssueUnsupportedPublicationStatus
	// IssuePlaceholderPublicationMetadata reports placeholder-only metadata on
	// an entry claiming published marketplace readiness.
	IssuePlaceholderPublicationMetadata = sdkregistry.IssuePlaceholderPublicationMetadata
	// IssueUnsupportedComponentType reports a componentType outside the
	// admitted discovery set.
	IssueUnsupportedComponentType = sdkregistry.IssueUnsupportedComponentType
	// IssueReservedComponentType reports the reserved reducer component type.
	IssueReservedComponentType = sdkregistry.IssueReservedComponentType
	// IssueUngrantedNamespace reports a rule-pack whose component ID sits
	// outside the publisher namespace. Index membership never grants runtime
	// trust; this check only keeps discovery metadata coherent.
	IssueUngrantedNamespace = sdkregistry.IssueUngrantedNamespace
)

// Types aliased from github.com/eshu-hq/eshu-sdk/registry.
type (
	Index              = sdkregistry.Index
	Entry              = sdkregistry.Entry
	ArtifactRef        = sdkregistry.ArtifactRef
	FactClaim          = sdkregistry.FactClaim
	EmittedGraph       = sdkregistry.EmittedGraph
	ConsumerContracts  = sdkregistry.ConsumerContracts
	ReducerContract    = sdkregistry.ReducerContract
	Telemetry          = sdkregistry.Telemetry
	SourceRef          = sdkregistry.SourceRef
	ReviewRef          = sdkregistry.ReviewRef
	Provenance         = sdkregistry.Provenance
	ConformanceProof   = sdkregistry.ConformanceProof
	Publication        = sdkregistry.Publication
	CompatibilityBadge = sdkregistry.CompatibilityBadge
	Revocation         = sdkregistry.Revocation
	Issue              = sdkregistry.Issue
	Report             = sdkregistry.Report
)

// Validate checks a static community extension index for deterministic
// contract, namespace, provenance, badge, and conformance errors while
// reserving core-owned fact kinds via facts.IsCoreFactKind.
func Validate(index Index) Report {
	return sdkregistry.ValidateWithOptions(index, sdkregistry.Options{
		ReservedFactKinds: facts.IsCoreFactKind,
	})
}
