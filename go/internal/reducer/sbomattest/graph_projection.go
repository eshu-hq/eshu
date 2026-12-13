// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"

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
