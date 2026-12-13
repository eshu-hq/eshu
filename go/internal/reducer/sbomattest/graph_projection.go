// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

// SBOMGraphProjector projects one scope generation's SBOM documents and
// attestation statements into the Neo4j supply-chain graph (#12258). The
// graphmodel Projector implements it.
type SBOMGraphProjector interface {
	ProjectSBOMAttestation(ctx context.Context, in graphmodel.SBOMInput) (graphmodel.WriteStats, error)
}

// sbomGraphAttachments copies every decision field by field. Attached is the
// same rule the component read model uses; the graph builder anchors a
// document only on the digest its attached decisions agree on.
func sbomGraphAttachments(decisions []SBOMAttestationAttachmentDecision) []graphmodel.SBOMAttachment {
	out := make([]graphmodel.SBOMAttachment, 0, len(decisions))
	for _, d := range decisions {
		out = append(out, graphmodel.SBOMAttachment{
			DocumentID:         d.DocumentID,
			ArtifactKind:       d.ArtifactKind,
			SubjectDigest:      d.SubjectDigest,
			SubjectKind:        d.SubjectKind,
			Attached:           isAttachedStatus(d.AttachmentStatus),
			Status:             string(d.AttachmentStatus),
			DocumentDigest:     d.DocumentDigest,
			Format:             d.Format,
			SpecVersion:        d.SpecVersion,
			VerificationStatus: d.VerificationStatus,
			ParseStatus:        d.ParseStatus,
			PredicateType:      d.SLSAProvenancePredicateType,
			BuilderID:          d.SLSAProvenanceBuilderID,
		})
	}
	return out
}

type sbomGraphOwner struct {
	scopeID, generationID string
}

// sbomGraphInputs returns one graph input per scope generation that owns a
// document or statement this pass decided: the intent's own generation first
// (its own facts, every decision), then each other owner in sorted order.
//
// A cross-scope document is loaded only because this generation's evidence
// (an oci.image_referrer, say) names its digest, and the attachment writer
// records its re-decided status here. Its graph node must follow, or a
// downgrade to subject_mismatch strands the HAS_SBOM, HAS_ATTESTATION, and
// CONTAINS_COMPONENT edges Neo4j already holds. Each owner's input carries
// only that owner's facts and the decisions of the documents it owns, so the
// node keeps its own (scope, generation) stamp and fence and its components
// come only from its own generation. A scope that owns no decided document
// is never projected.
func sbomGraphInputs(
	scopeID, generationID string,
	ownFacts, envelopes []facts.Envelope,
	decisions []SBOMAttestationAttachmentDecision,
) []graphmodel.SBOMInput {
	inputs := []graphmodel.SBOMInput{{
		ScopeID: scopeID, GenerationID: generationID, Envelopes: ownFacts,
		Attachments: sbomGraphAttachments(decisions),
	}}
	byDocument := map[string][]SBOMAttestationAttachmentDecision{}
	for _, d := range decisions {
		byDocument[d.DocumentID] = append(byDocument[d.DocumentID], d)
	}
	self := sbomGraphOwner{scopeID: scopeID, generationID: generationID}
	own := make(map[string]struct{}, len(ownFacts))
	for _, env := range ownFacts {
		own[env.FactID] = struct{}{}
	}
	owned := map[sbomGraphOwner]map[string]struct{}{}
	for _, env := range envelopes {
		owner := sbomGraphOwner{scopeID: env.ScopeID, generationID: env.GenerationID}
		if _, isOwn := own[env.FactID]; isOwn || owner == self || env.IsTombstone {
			continue
		}
		var id string
		switch env.FactKind {
		case chain.SBOMDocumentFactKind:
			id = payloadcore.FirstNonBlank(payloadcore.PayloadString(env.Payload, "document_id"), env.FactID)
		case chain.AttestationStatementFactKind:
			id = payloadcore.FirstNonBlank(payloadcore.PayloadString(env.Payload, "statement_id"), env.FactID)
		default:
			continue
		}
		if _, decided := byDocument[id]; !decided {
			continue
		}
		if owned[owner] == nil {
			owned[owner] = map[string]struct{}{}
		}
		owned[owner][id] = struct{}{}
	}
	owners := make([]sbomGraphOwner, 0, len(owned))
	for owner := range owned {
		owners = append(owners, owner)
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i].scopeID != owners[j].scopeID {
			return owners[i].scopeID < owners[j].scopeID
		}
		return owners[i].generationID < owners[j].generationID
	})
	for _, owner := range owners {
		var ownerFacts []facts.Envelope
		for _, env := range envelopes {
			if env.ScopeID == owner.scopeID && env.GenerationID == owner.generationID {
				ownerFacts = append(ownerFacts, env)
			}
		}
		ids := make([]string, 0, len(owned[owner]))
		for id := range owned[owner] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var ownerDecisions []SBOMAttestationAttachmentDecision
		for _, id := range ids {
			ownerDecisions = append(ownerDecisions, byDocument[id]...)
		}
		inputs = append(inputs, graphmodel.SBOMInput{
			ScopeID: owner.scopeID, GenerationID: owner.generationID, Envelopes: ownerFacts,
			Attachments: sbomGraphAttachments(ownerDecisions),
		})
	}
	return inputs
}
