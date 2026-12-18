// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func resourceKey(meta *ResourceMetadata) string {
	return meta.Label + "\x00" + meta.UID
}

func hasResourceBoundClaim(claims []ownershipClaim) bool {
	for _, claim := range claims {
		if claim.resource != nil {
			return true
		}
	}
	return false
}

// visibleResources returns the distinct physical resources a caller may see
// for one selector, sorted by label then UID. Unscoped callers see every
// anchored resource (including unowned ones). Scoped callers see only
// resources that contributed at least one claim after grant filtering, so
// ungranted resources never reveal their existence through ambiguity.
func visibleResources(
	anchored []anchoredResource,
	claims []ownershipClaim,
	access querycontract.RepositoryAccessFilter,
) []ResourceMetadata {
	var allowed map[string]bool
	if access.Scoped() {
		allowed = make(map[string]bool, len(claims))
		for _, claim := range claims {
			if claim.resource != nil {
				allowed[resourceKey(claim.resource)] = true
			}
		}
	}
	seen := make(map[string]bool, len(anchored))
	out := make([]ResourceMetadata, 0, len(anchored))
	for _, item := range anchored {
		key := resourceKey(&item.meta)
		if seen[key] || (allowed != nil && !allowed[key]) {
			continue
		}
		seen[key] = true
		out = append(out, item.meta)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].UID < out[j].UID
	})
	return out
}

// buildAmbiguousResourceResult reports ambiguous_resource_selector with one
// candidate per (resource, winning-tier repository owner) pair, bounded by
// MaxCandidates. Resources without any visible owner appear without a repository.
func buildAmbiguousResourceResult(
	base ResolutionResult,
	resources []ResourceMetadata,
	claims []ownershipClaim,
	repoMetaByID map[string]repoMetadata,
) ResolutionResult {
	byResource := make(map[string][]ownershipClaim, len(resources))
	for _, claim := range claims {
		if claim.resource != nil {
			key := resourceKey(claim.resource)
			byResource[key] = append(byResource[key], claim)
		}
	}
	var candidates []Candidate
	for i := range resources {
		meta := resources[i]
		resClaims := byResource[resourceKey(&meta)]
		if len(resClaims) == 0 {
			candidates = append(candidates, Candidate{Resource: cloneResourceMetadata(&meta)})
			continue
		}
		winning := resClaims[0].tierRank
		for _, claim := range resClaims[1:] {
			if claim.tierRank < winning {
				winning = claim.tierRank
			}
		}
		var top []ownershipClaim
		for _, claim := range resClaims {
			if claim.tierRank == winning {
				top = append(top, claim)
			}
		}
		for _, owner := range mergeClaimsByRepository(top, repoMetaByID) {
			candidates = append(candidates, Candidate{
				RepositoryID:   owner.repositoryID,
				RepoSlug:       resolveRepoSlug(owner.repoSlug, owner.remoteURL),
				RepositoryName: owner.repositoryName,
				MatchBasis:     owner.matchBasis,
				Confidence:     owner.confidence,
				EvidenceKinds:  owner.evidenceKinds,
				Resource:       cloneResourceMetadata(&meta),
			})
		}
	}
	base.Status = StatusAmbiguous
	base.Reason = ReasonAmbiguousResourceSelector
	if len(candidates) > MaxCandidates {
		candidates = candidates[:MaxCandidates]
		base.CandidatesTruncated = true
	}
	base.Candidates = candidates
	return base
}
