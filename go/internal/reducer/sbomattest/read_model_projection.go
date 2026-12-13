// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"

	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

// SBOMComponentProjector projects one scope generation's SBOM components into
// sbom_components_current (#12257). *supplyreadmodel.Projector implements it.
type SBOMComponentProjector interface {
	ProjectSBOMComponents(ctx context.Context, req supplyreadmodel.SBOMRequest) (supplyreadmodel.Result, error)
}

// isAttachedStatus reports whether a decision attached its document to a
// subject. Only an attached document lends its subject digest, repositories,
// and workloads to the component read model.
func isAttachedStatus(status SBOMAttachmentStatus) bool {
	switch status {
	case SBOMAttachmentAttachedVerified, SBOMAttachmentAttachedUnverified, SBOMAttachmentAttachedParseOnly:
		return true
	default:
		return false
	}
}

// sbomDocumentContexts maps each attached document to the subject context its
// decisions name, merging repositories and workloads across decisions. The
// projector sorts and deduplicates the ID lists.
func sbomDocumentContexts(decisions []SBOMAttestationAttachmentDecision) map[string]supplyreadmodel.DocumentContext {
	out := map[string]supplyreadmodel.DocumentContext{}
	for _, d := range decisions {
		if d.DocumentID == "" || !isAttachedStatus(d.AttachmentStatus) {
			continue
		}
		ctx := out[d.DocumentID]
		if ctx.SubjectDigest == "" {
			ctx.SubjectDigest = d.SubjectDigest
		}
		ctx.RepositoryIDs = append(ctx.RepositoryIDs, d.RepositoryIDs...)
		ctx.WorkloadIDs = append(ctx.WorkloadIDs, d.WorkloadIDs...)
		out[d.DocumentID] = ctx
	}
	return out
}
