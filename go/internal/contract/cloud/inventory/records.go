// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"time"
)

// SourceLayer classifies which evidence layer a cloud-inventory record carries.
// Declared, applied, and observed are distinct inputs; the admission path keeps
// them separate so a provider observation never overwrites declared IaC truth.
type SourceLayer string

const (
	// SourceLayerDeclared marks source-controlled IaC intent (Terraform/GitOps
	// declaration) for a resource identity.
	SourceLayerDeclared SourceLayer = "declared"
	// SourceLayerApplied marks applied state evidence (Terraform state) for a
	// resource identity.
	SourceLayerApplied SourceLayer = "applied"
	// SourceLayerObserved marks direct provider control-plane observation for a
	// resource identity.
	SourceLayerObserved SourceLayer = "observed"
)

// CloudInventoryRecord is one provider cloud-inventory source fact projected
// into the fields the shared admission path needs. RawIdentity is the provider
// raw identity preserved by the collector: an AWS ARN, a GCP Cloud Asset
// Inventory full resource name, or an Azure ARM resource id.
type CloudInventoryRecord struct {
	// Provider is the source provider token (aws, gcp, azure, ...).
	Provider string
	// FactKind is the provider-specific source fact kind, preserved unchanged.
	FactKind string
	// RawIdentity is the provider raw identity the reducer resolves into a uid.
	RawIdentity string
	// ResourceType is the provider resource type, kept as bounded evidence.
	ResourceType string
	// AccountID is the raw provider account/tenant identifier read directly
	// from the source fact's own identity fields: aws_resource.account_id,
	// gcp_cloud_resource.project_id, or azure_cloud_resource.subscription_id
	// (go/internal/storage/postgres/cloud_inventory_evidence.go's
	// cloudInventorySourceFactMapping.accountIDKey). It is never derived from
	// the ingestion scope: a canonical scope id is a derived, opaque per-
	// collector-partition identifier (for AWS, one partition per
	// account+region+service claim) that can differ from the account number
	// even within one account, so scope_id was never a safe stand-in for it
	// (#5238).
	AccountID string
	// SourceLayer classifies the evidence layer of this record.
	SourceLayer SourceLayer
	// Attributes carries bounded redaction-safe typed-depth attributes from the
	// provider source fact (e.g. table_type, schema_field_count, kms_key_name).
	// Only observed-layer facts carry attributes; nil means no attributes.
	Attributes map[string]any
}

// CloudInventoryEvidenceLoader loads provider cloud-inventory source facts for
// one scope generation. Implementations must bound the load to the supplied
// scope and generation so stale generations cannot leak rows into a newer
// admission.
type CloudInventoryEvidenceLoader interface {
	// LoadCloudInventoryEvidence returns the provider cloud-inventory records in
	// scope for the given generation.
	LoadCloudInventoryEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]CloudInventoryRecord, error)
}

// CloudIdentityPolicyEvidenceRecord is one provider identity-policy source fact
// projected into the fields the shared admission path needs to attach it to a
// canonical CloudResource identity. RawIdentity is the provider resource
// identity; principal, client, object, and tenant values are keyed
// fingerprints, never raw GUIDs.
type CloudIdentityPolicyEvidenceRecord struct {
	// Provider is the source provider token.
	Provider string
	// RawIdentity is the provider raw identity that owns the policy evidence.
	RawIdentity string
	// EvidenceKey is a stable source-fact key used for deterministic ordering
	// and deduplication. It must not contain raw principal values.
	EvidenceKey string
	// IdentityType is the bounded identity or assignment type.
	IdentityType string
	// RoleClass is a bounded role/action class when present.
	RoleClass string
	// PrincipalFingerprint is the keyed principal marker.
	PrincipalFingerprint string
	// ClientFingerprint is the keyed client marker.
	ClientFingerprint string
	// ObjectFingerprint is the keyed object marker.
	ObjectFingerprint string
	// TenantFingerprint is the keyed tenant marker.
	TenantFingerprint string
}

// CloudIdentityPolicyEvidenceLoader loads identity-policy source facts for one
// scope generation. Implementations must bound the load to the supplied scope
// and generation so stale generations cannot leak policy evidence into a newer
// admission.
type CloudIdentityPolicyEvidenceLoader interface {
	// LoadCloudIdentityPolicyEvidence returns identity-policy evidence records in
	// scope for the generation.
	LoadCloudIdentityPolicyEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]CloudIdentityPolicyEvidenceRecord, error)
}

// CloudResourceChangeEvidenceRecord is one provider resource-change source fact
// projected into the fields the shared admission path may attach as freshness
// evidence. RawIdentity is the changed provider resource identity; it is used
// only for canonical uid resolution and must not be persisted in readback
// evidence.
type CloudResourceChangeEvidenceRecord struct {
	Provider                 string
	RawIdentity              string
	EvidenceKey              string
	ChangeType               string
	ChangeTime               time.Time
	Operation                string
	ClientType               string
	ActorClass               string
	ActorFingerprint         string
	ChangedPropertyPaths     []string
	ChangedPropertyTruncated bool
	TombstoneCandidate       bool
}

// CloudResourceChangeEvidenceLoader loads resource-change source facts for the
// inventory admission generation. Provider implementations may map the supplied
// inventory scope/generation to a sibling resource-change lane, but the final
// read must stay bounded to one current source generation so stale freshness
// evidence cannot leak into a newer admission.
type CloudResourceChangeEvidenceLoader interface {
	// LoadCloudResourceChangeEvidence returns resource-change records relevant
	// to the supplied inventory admission scope and generation.
	LoadCloudResourceChangeEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]CloudResourceChangeEvidenceRecord, error)
}

// CloudTagEvidenceRecord is one tag-evidence source fact (e.g.
// azure_tag_observation) projected into the fields the shared admission path
// needs to attach its fingerprints to a canonical CloudResource identity.
// RawIdentity is the provider raw identity (the tag subject) that resolves into
// the same cloud_resource_uid as the resource it describes.
type CloudTagEvidenceRecord struct {
	// Provider is the source provider token (aws, gcp, azure, ...).
	Provider string
	// RawIdentity is the tag subject's provider raw identity, resolved to a uid.
	RawIdentity string
	// TagValueFingerprints maps tag key -> keyed value fingerprint marker. Tag
	// value text is never present; the collector already fingerprinted it.
	TagValueFingerprints map[string]string
}

// CloudTagEvidenceLoader loads tag-evidence source facts for one scope
// generation. Implementations must bound the load to the supplied scope and
// generation so stale generations cannot leak tag evidence into a newer
// admission.
type CloudTagEvidenceLoader interface {
	// LoadCloudTagEvidence returns the tag-evidence records in scope for the
	// generation.
	LoadCloudTagEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]CloudTagEvidenceRecord, error)
}
