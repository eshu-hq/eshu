// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

// MarshalImpactPublicationSetDocument renders the canonical publication
// document for one validated set. The set is already sorted by its builder;
// dependency order is pinned here so the database set hashes stay stable
// across identical retries.
func MarshalImpactPublicationSetDocument(set ProtectedScanImpactPublicationSet) ([]byte, error) {
	document := ImpactPublicationSetDocument{
		StaticFindings:     make([]ImpactPublicationStaticFindingJSON, 0, len(set.StaticFindings)),
		TargetPublications: make([]ImpactPublicationTargetJSON, 0, len(set.TargetPublications)),
	}
	for _, finding := range set.StaticFindings {
		entry := ImpactPublicationStaticFindingJSON{
			FindingFactID:    finding.FactID,
			PayloadJSON:      finding.PayloadJSON,
			AdvisoryEvidence: make([]ImpactPublicationStaticEvidenceJSON, 0, len(finding.AdvisoryEvidence)),
		}
		for _, evidence := range finding.AdvisoryEvidence {
			entry.AdvisoryEvidence = append(entry.AdvisoryEvidence,
				ImpactPublicationStaticEvidenceJSON(evidence))
		}
		document.StaticFindings = append(document.StaticFindings, entry)
	}
	for _, publication := range set.TargetPublications {
		witness := publication.Witness
		entry := ImpactPublicationTargetJSON{
			ScanTargetID:             witness.ScanTargetID,
			ScanGenerationID:         witness.ScanGenerationID,
			BindingID:                witness.BindingID,
			WorkItemID:               witness.WorkItemID,
			ClaimID:                  witness.ClaimID,
			ClaimFencingToken:        witness.ClaimFencingToken,
			ClaimOwnerID:             witness.ClaimOwnerID,
			AnalysisVersion:          witness.AnalysisVersion,
			TenantID:                 witness.TenantID,
			WorkspaceID:              witness.WorkspaceID,
			FindingPayloads:          make([]ImpactPublicationFindingJSON, 0, len(publication.FindingPayloads)),
			EvidenceAssociations:     make([]ImpactPublicationEvidenceJSON, 0, len(publication.EvidenceAssociations)),
			IntrinsicEvidenceFactIDs: append([]string{}, witness.IntrinsicEvidenceFactIDs...),
			AuthorityDependencies:    make([]ImpactPublicationDependencyJSON, 0, len(witness.AuthorityDependencies)),
		}
		for _, payload := range publication.FindingPayloads {
			entry.FindingPayloads = append(entry.FindingPayloads,
				ImpactPublicationFindingJSON(payload))
		}
		for _, association := range publication.EvidenceAssociations {
			entry.EvidenceAssociations = append(entry.EvidenceAssociations,
				ImpactPublicationEvidenceJSON(association))
		}
		for _, dependency := range witness.AuthorityDependencies {
			entry.AuthorityDependencies = append(entry.AuthorityDependencies, ImpactPublicationDependencyJSON{
				Kind:               dependency.Kind,
				ScanTargetID:       dependency.ScanTargetID,
				ID:                 dependency.ID,
				RevisionID:         dependency.RevisionID,
				AuthorityEpoch:     dependency.AuthorityEpoch,
				AdvisoryScopeEpoch: dependency.AdvisoryScopeEpoch,
				AdvisoryScopeID:    dependency.AdvisoryScopeID,
				AdvisoryGeneration: dependency.AdvisoryGenerationID,
				ConfigFingerprint:  dependency.ConfigFingerprint,
				ProviderID:         dependency.ProviderID,
				TrustedSourceClass: dependency.TrustedSourceClass,
				ContentProfile:     dependency.ContentProfile,
			})
		}
		slices.Sort(entry.IntrinsicEvidenceFactIDs)
		sort.Slice(entry.EvidenceAssociations, func(i, j int) bool {
			a, b := entry.EvidenceAssociations[i], entry.EvidenceAssociations[j]
			if a.FindingFactID != b.FindingFactID {
				return a.FindingFactID < b.FindingFactID
			}
			return a.EvidenceFactID < b.EvidenceFactID
		})
		sort.Slice(entry.AuthorityDependencies, func(i, j int) bool {
			a, b := entry.AuthorityDependencies[i], entry.AuthorityDependencies[j]
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			if a.ID != b.ID {
				return a.ID < b.ID
			}
			return a.AuthorityEpoch < b.AuthorityEpoch
		})
		document.TargetPublications = append(document.TargetPublications, entry)
	}
	marshaled, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("marshal protected impact publication set document: %w", err)
	}
	return marshaled, nil
}

// ProtectedScanImpactAuthorizer locks and validates the complete authorized
// source and advisory set before the impact conflict lock or any fact write.
// The transaction must retain these locks until publication commits or rolls
// back, and reject a later publish call with a different set.
type ProtectedScanImpactAuthorizer interface {
	AuthorizeProtectedScanImpactResults(context.Context, ProtectedScanImpactPublicationSet) error
}

// ProtectedScanImpactPublisher atomically persists and rechecks protected
// target publications inside the transaction that writes their finding facts.
type ProtectedScanImpactPublisher interface {
	PublishProtectedScanImpactResults(context.Context, ProtectedScanImpactPublicationSet) error
}

// ProtectedScanImpactPublicationSet accompanies one complete union of static
// and derived findings in the same fenced reducer write transaction.
type ProtectedScanImpactPublicationSet struct {
	CompleteSet          bool
	ImpactScopeID        string
	ImpactGenerationID   string
	ImpactFencingToken   int64
	StaticFindingFactIDs []string
	StaticFindings       []ProtectedStaticImpactFinding
	TargetPublications   []ProtectedScanImpactTargetPublication
}

// ImpactPublicationTargetJSON is the canonical JSON encoding of one protected
// scan-target publication: the claim identity with its finding payloads and
// evidence associations.
type ImpactPublicationTargetJSON struct {
	ScanTargetID             string                            `json:"scan_target_id"`
	ScanGenerationID         string                            `json:"scan_generation_id"`
	BindingID                string                            `json:"binding_id"`
	WorkItemID               string                            `json:"work_item_id"`
	ClaimID                  string                            `json:"claim_id"`
	ClaimFencingToken        int64                             `json:"claim_fencing_token"`
	ClaimOwnerID             string                            `json:"claim_owner_id"`
	AnalysisVersion          string                            `json:"analysis_version"`
	TenantID                 string                            `json:"tenant_id"`
	WorkspaceID              string                            `json:"workspace_id"`
	FindingPayloads          []ImpactPublicationFindingJSON    `json:"finding_payloads"`
	EvidenceAssociations     []ImpactPublicationEvidenceJSON   `json:"evidence_associations"`
	IntrinsicEvidenceFactIDs []string                          `json:"intrinsic_evidence_fact_ids"`
	AuthorityDependencies    []ImpactPublicationDependencyJSON `json:"authority_dependencies"`
}

// ImpactPublicationStaticEvidenceJSON is the canonical JSON encoding of one
// static advisory evidence registration: the evidence fact pinned to its
// generation receipt and exact accepted payload hash.
type ImpactPublicationStaticEvidenceJSON struct {
	EvidenceFactID      string `json:"evidence_fact_id"`
	RegistrationID      string `json:"registration_id"`
	GenerationReceiptID string `json:"generation_receipt_id"`
	RegistrationEpoch   int64  `json:"registration_epoch"`
	ActivationEpoch     int64  `json:"activation_epoch"`
	EvidencePayloadSHA  string `json:"evidence_payload_sha256"`
}

// ImpactPublicationStaticFindingJSON is the canonical JSON encoding of one
// static finding with its advisory evidence.
type ImpactPublicationStaticFindingJSON struct {
	FindingFactID    string                                `json:"finding_fact_id"`
	PayloadJSON      string                                `json:"payload_json"`
	AdvisoryEvidence []ImpactPublicationStaticEvidenceJSON `json:"advisory_evidence"`
}

// ImpactPublicationSetDocument is the canonical set encoding the protected
// publication entrypoints consume. Slices are never null (the SQL splits
// them unconditionally), dependency order is pinned for hash stability, and
// no protected identifier beyond the publication witnesses leaves this
// document: finding payloads are the public canonical bytes.
type ImpactPublicationSetDocument struct {
	StaticFindings     []ImpactPublicationStaticFindingJSON `json:"static_findings"`
	TargetPublications []ImpactPublicationTargetJSON        `json:"target_publications"`
}

// ProtectedScanImpactTargetPublication is the complete derived result for one
// boundary-local scan target and its original scanner attempt.
type ProtectedScanImpactTargetPublication struct {
	Witness              ScanImpactPublicationWitness
	FindingFactIDs       []string
	FindingPayloads      []ProtectedScanImpactFindingPayload
	EvidenceAssociations []ProtectedScanImpactEvidenceAssociation
}

// ProtectedScanImpactAdvisoryEvidence binds one advisory fact to the exact
// protected registration or private binding that authorized its use.
type ProtectedScanImpactAdvisoryEvidence struct {
	EvidenceFactID string
	AuthorityKind  string
	AuthorityID    string
	AuthorityEpoch int64
}

// ProtectedStaticImpactFinding carries the full static fact payload and every
// public advisory dependency used to derive it. An empty dependency list is
// an explicit independent finding, not missing authority metadata.
type ProtectedStaticImpactFinding struct {
	FactID           string
	PayloadJSON      string
	AdvisoryEvidence []ProtectedStaticImpactPublicAdvisoryEvidence
}

// ProtectedStaticImpactPublicAdvisoryEvidence pins one public advisory fact to
// its registered generation receipt and exact accepted payload hash.
type ProtectedStaticImpactPublicAdvisoryEvidence struct {
	EvidenceFactID      string
	RegistrationID      string
	GenerationReceiptID string
	RegistrationEpoch   int64
	ActivationEpoch     int64
	EvidencePayloadSHA  string
}

// ImpactPublicationDependencyJSON is the canonical JSON encoding of one
// advisory authority dependency of a publication witness.
type ImpactPublicationDependencyJSON struct {
	Kind               string `json:"kind"`
	ScanTargetID       string `json:"scan_target_id"`
	ID                 string `json:"id"`
	RevisionID         string `json:"revision_id"`
	AuthorityEpoch     int64  `json:"authority_epoch"`
	AdvisoryScopeEpoch int64  `json:"advisory_scope_epoch"`
	AdvisoryScopeID    string `json:"advisory_scope_id"`
	AdvisoryGeneration string `json:"advisory_generation_id"`
	ConfigFingerprint  string `json:"config_fingerprint"`
	ProviderID         string `json:"provider_id"`
	TrustedSourceClass string `json:"trusted_source_class"`
	ContentProfile     string `json:"content_profile"`
}

// ImpactPublicationEvidenceJSON is the canonical JSON encoding of one
// finding-to-evidence association of a publication witness.
type ImpactPublicationEvidenceJSON struct {
	FindingFactID  string `json:"finding_fact_id"`
	EvidenceFactID string `json:"evidence_fact_id"`
	EvidenceClass  string `json:"evidence_class"`
	AuthorityKind  string `json:"authority_kind"`
	AuthorityID    string `json:"authority_id"`
	AuthorityEpoch int64  `json:"authority_epoch"`
}

// ImpactPublicationFindingJSON is the canonical JSON encoding of one finding
// payload of a publication witness.
type ImpactPublicationFindingJSON struct {
	FactID      string `json:"fact_id"`
	PayloadJSON string `json:"payload_json"`
}

// ProtectedScanImpactFindingPayload is the canonical public finding content
// pinned by one immutable protected publication revision. The database hashes
// the full sorted set before fact upsert, then rejects a conflicting retry at
// the same impact fence even when the logical finding fact IDs are unchanged.
type ProtectedScanImpactFindingPayload struct {
	FactID      string
	PayloadJSON string
}

// ProtectedScanImpactEvidenceAssociation links a derived finding to one
// contributing fact without placing the target association in public payload.
type ProtectedScanImpactEvidenceAssociation struct {
	FindingFactID  string
	EvidenceFactID string
	EvidenceClass  string
	AuthorityKind  string
	AuthorityID    string
	AuthorityEpoch int64
}

// ScanImpactPublicationWitness pins a complete target result to the protected
// scanner completion receipt. The database rechecks this witness and current
// source/advisory authority before accepting the publication.
type ScanImpactPublicationWitness struct {
	ScanTargetID             string
	ScanGenerationID         string
	BindingID                string
	WorkItemID               string
	AnalysisVersion          string
	ClaimID                  string
	ClaimFencingToken        int64
	ClaimOwnerID             string
	TenantID                 string
	WorkspaceID              string
	IntrinsicEvidenceFactIDs []string
	AdvisoryEvidence         []ProtectedScanImpactAdvisoryEvidence
	AuthorityDependencies    []AdvisoryAuthorityDependency
	Complete                 bool
}
