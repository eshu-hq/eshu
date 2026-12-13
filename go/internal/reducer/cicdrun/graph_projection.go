// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

// CICDGraphProjector projects one scope generation's CI runs and deployments
// into the Neo4j supply-chain graph (#12258). The graphmodel Projector
// implements it.
type CICDGraphProjector interface {
	ProjectCICD(ctx context.Context, in graphmodel.CICDInput) (graphmodel.WriteStats, error)
}

// cicdGraphRunImages keeps the exact decisions whose canonical target is a
// container image: the same admission the workflow-image BUILT_FROM edges
// use, without the workflow-image provider filter. A derived or rejected
// decision never becomes a PRODUCES_IMAGE edge.
func cicdGraphRunImages(decisions []CICDRunCorrelationDecision) []graphmodel.RunImage {
	var out []graphmodel.RunImage
	for _, d := range decisions {
		digest := strings.TrimSpace(d.ArtifactDigest)
		if d.Outcome != CICDRunCorrelationExact || d.CanonicalTarget != "container_image" || digest == "" {
			continue
		}
		out = append(out, graphmodel.RunImage{Provider: d.Provider, RunID: d.RunID, RunAttempt: d.RunAttempt, Digest: digest})
	}
	return out
}
