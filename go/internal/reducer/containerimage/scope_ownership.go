// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func collectContainerImageScopeLocalFactIDs(
	localEnvelopes []facts.Envelope,
	ciActive []facts.Envelope,
	ownerRepositoryID string,
) map[string]struct{} {
	capacity := len(localEnvelopes)
	if ownerRepositoryID != "" {
		capacity += len(ciActive)
	}
	factIDs := make(map[string]struct{}, capacity)
	for _, envelope := range localEnvelopes {
		if id := strings.TrimSpace(envelope.FactID); id != "" {
			factIDs[id] = struct{}{}
		}
	}
	if ownerRepositoryID != "" {
		for _, envelope := range ciActive {
			if id := strings.TrimSpace(envelope.FactID); id != "" {
				factIDs[id] = struct{}{}
			}
		}
	}
	return factIDs
}

func filterContainerImageIdentityDecisionsForScope(
	scopeID string,
	ownerRepositoryID string,
	scopeLocalFactIDs map[string]struct{},
	decisions []ContainerImageIdentityDecision,
) []ContainerImageIdentityDecision {
	ociScopePrefix := canonicalOCIRegistryScopePrefix(scopeID)
	filtered := make([]ContainerImageIdentityDecision, 0, len(decisions))
	for _, decision := range decisions {
		if containerImageIdentityDecisionOwnedByScope(decision, ownerRepositoryID, ociScopePrefix, scopeLocalFactIDs) {
			filtered = append(filtered, decision)
		}
	}
	return filtered
}

func containerImageIdentityDecisionOwnedByScope(
	decision ContainerImageIdentityDecision,
	ownerRepositoryID string,
	ociScopePrefix string,
	scopeLocalFactIDs map[string]struct{},
) bool {
	for _, factID := range decision.EvidenceFactIDs {
		if _, ok := scopeLocalFactIDs[strings.TrimSpace(factID)]; ok {
			return true
		}
	}
	if ownerRepositoryID != "" {
		if strings.TrimSpace(decision.RepositoryID) == ownerRepositoryID ||
			slices.Contains(decision.SourceRepositoryIDs, ownerRepositoryID) ||
			slices.Contains(decision.BuildProvenanceRepositoryIDs, ownerRepositoryID) ||
			slices.Contains(decision.BaseImageForRepositoryIDs, ownerRepositoryID) {
			return true
		}
	}
	if ociScopePrefix != "" {
		if repoID := canonicalDecisionOCIRepositoryID(decision); repoID != "" &&
			(repoID == ociScopePrefix || strings.HasPrefix(repoID, ociScopePrefix+"/")) {
			return true
		}
	}
	return false
}

func canonicalOCIRegistryScopePrefix(scopeID string) string {
	const scheme = "oci-registry://"
	normalized := strings.TrimRight(strings.ToLower(strings.TrimSpace(scopeID)), "/")
	if !strings.HasPrefix(normalized, scheme) || len(normalized) == len(scheme) {
		return ""
	}
	return normalized
}

func canonicalDecisionOCIRepositoryID(decision ContainerImageIdentityDecision) string {
	const scheme = "oci-registry://"
	repoID := strings.TrimSpace(decision.RepositoryID)
	if repoID == "" {
		if parsed, ok := ParseContainerImageRef(decision.ImageRef); ok {
			repoID = repositoryIDFromKey(parsed.RepositoryKey)
		}
	}
	normalized := strings.TrimRight(strings.ToLower(repoID), "/")
	if !strings.HasPrefix(normalized, scheme) || len(normalized) == len(scheme) {
		return ""
	}
	return normalized
}
