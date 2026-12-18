// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
)

type anchoredResource struct {
	meta         ResourceMetadata
	owningRepoID string
}

type ownershipClaim struct {
	tierRank       int
	matchBasis     string
	confidence     string
	repositoryID   string
	repoSlug       string
	repositoryName string
	remoteURL      string
	evidenceKinds  []string
	resource       *ResourceMetadata
}

type repoMetadata struct {
	id        string
	name      string
	repoSlug  string
	remoteURL string
}

func resolveSelector(
	rawSelector string,
	trimmedSelector string,
	anchored []anchoredResource,
	provenanceByResource map[string][]ownershipClaim,
	repoMatches []selector.AmbiguousCandidate,
	repoMetaByID map[string]repoMetadata,
	catalogByKey map[string][]querycontract.ServiceCatalogCorrelationRow,
	access querycontract.RepositoryAccessFilter,
) ResolutionResult {
	base := ResolutionResult{
		Selector:           rawSelector,
		Status:             StatusUnresolved,
		DefaultCodeowners:  []string{},
		PathOverrideOwners: []codeowners.PathOverrideRow{},
		HasCodeowners:      false,
	}

	claims := collectSelectorClaims(
		trimmedSelector,
		anchored,
		provenanceByResource,
		repoMatches,
		repoMetaByID,
		catalogByKey,
		access,
	)
	if len(claims) == 0 {
		return buildUnresolvedResult(base, anchored, access)
	}

	// Distinct physical resources must never be collapsed by repository ID:
	// the same repository can own the same-named resource in several accounts.
	if visible := visibleResources(anchored, claims, access); len(visible) > 1 {
		return buildAmbiguousResourceResult(base, visible, claims)
	}

	winningTier := claims[0].tierRank
	for _, claim := range claims[1:] {
		if claim.tierRank < winningTier {
			winningTier = claim.tierRank
		}
	}

	winningClaims := make([]ownershipClaim, 0, len(claims))
	for _, claim := range claims {
		if claim.tierRank == winningTier {
			winningClaims = append(winningClaims, claim)
		}
	}

	merged := mergeClaimsByRepository(winningClaims, repoMetaByID)
	if len(merged) == 1 {
		winner := merged[0]
		res := base
		res.Status = StatusResolved
		res.MatchBasis = winner.matchBasis
		res.Confidence = winner.confidence
		res.EvidenceKinds = winner.evidenceKinds
		res.Resource = cloneResourceMetadata(winner.resource)
		res.RepositoryID = winner.repositoryID
		res.RepoSlug = resolveRepoSlug(winner.repoSlug, winner.remoteURL)
		res.RepositoryName = winner.repositoryName
		return res
	}

	// Strict fail-closed ambiguity at winning tier: never fall through to lower tiers.
	res := base
	res.Status = StatusAmbiguous
	res.MatchBasis = winningTierBasis(winningTier, merged)
	res.Confidence = merged[0].confidence
	if winningTier == tierRepositorySelector {
		res.Reason = ReasonAmbiguousRepositorySelector
	} else {
		res.Reason = ReasonAmbiguousRepositoryOwnership
	}
	if sharedRes := singleSharedResource(merged); sharedRes != nil {
		res.Resource = cloneResourceMetadata(sharedRes)
	}

	truncated := len(merged) > MaxCandidates
	limit := len(merged)
	if limit > MaxCandidates {
		limit = MaxCandidates
	}
	candidates := make([]Candidate, 0, limit)
	for _, item := range merged[:limit] {
		candidates = append(candidates, Candidate{
			RepositoryID:   item.repositoryID,
			RepoSlug:       resolveRepoSlug(item.repoSlug, item.remoteURL),
			RepositoryName: item.repositoryName,
			MatchBasis:     item.matchBasis,
			Confidence:     item.confidence,
			EvidenceKinds:  item.evidenceKinds,
			Resource:       cloneResourceMetadata(item.resource),
		})
	}
	res.Candidates = candidates
	res.CandidatesTruncated = truncated
	return res
}

func collectSelectorClaims(
	trimmedSelector string,
	anchored []anchoredResource,
	provenanceByResource map[string][]ownershipClaim,
	repoMatches []selector.AmbiguousCandidate,
	repoMetaByID map[string]repoMetadata,
	catalogByKey map[string][]querycontract.ServiceCatalogCorrelationRow,
	access querycontract.RepositoryAccessFilter,
) []ownershipClaim {
	var claims []ownershipClaim

	for i := range anchored {
		item := anchored[i]
		metaCopy := item.meta
		physKey := item.meta.Label + "\x00" + item.meta.UID
		for _, prov := range provenanceByResource[physKey] {
			prov.resource = &metaCopy
			claims = append(claims, prov)
		}
		if item.owningRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(item.owningRepoID)) {
			meta := repoMetaByID[item.owningRepoID]
			claims = append(claims, ownershipClaim{
				tierRank:       tierOwningRepoID,
				matchBasis:     MatchBasisOwningRepoID,
				confidence:     ConfidenceExact,
				repositoryID:   item.owningRepoID,
				repoSlug:       meta.repoSlug,
				repositoryName: meta.name,
				remoteURL:      meta.remoteURL,
				resource:       &metaCopy,
			})
		}
		if !access.Scoped() && item.meta.Name != "" {
			claims = append(claims, catalogClaimsForKey(item.meta.Name, &metaCopy, catalogByKey, repoMetaByID, access)...)
		}
	}

	var singleAnchored *ResourceMetadata
	if !access.Scoped() && len(anchored) == 1 {
		copyMeta := anchored[0].meta
		singleAnchored = &copyMeta
	}
	claims = append(claims, catalogClaimsForKey(trimmedSelector, singleAnchored, catalogByKey, repoMetaByID, access)...)

	for _, match := range repoMatches {
		if match.RepoID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(match.RepoID) {
			continue
		}
		meta := repoMetaByID[match.RepoID]
		name := meta.name
		if name == "" {
			name = match.RepoName
		}
		claims = append(claims, ownershipClaim{
			tierRank:       tierRepositorySelector,
			matchBasis:     MatchBasisRepositorySelector,
			confidence:     ConfidenceExact,
			repositoryID:   match.RepoID,
			repoSlug:       meta.repoSlug,
			repositoryName: name,
			remoteURL:      meta.remoteURL,
		})
	}

	return claims
}

func catalogClaimsForKey(
	key string,
	res *ResourceMetadata,
	catalogByKey map[string][]querycontract.ServiceCatalogCorrelationRow,
	repoMetaByID map[string]repoMetadata,
	access querycontract.RepositoryAccessFilter,
) []ownershipClaim {
	rows := catalogByKey[key]
	if len(rows) == 0 {
		return nil
	}
	out := make([]ownershipClaim, 0, len(rows))
	for _, row := range rows {
		if row.RepositoryID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(row.RepositoryID) {
			continue
		}
		var (
			tierRank   int
			matchBasis string
			confidence string
		)
		switch row.Outcome {
		case "exact":
			tierRank = tierServiceCatalogExact
			matchBasis = MatchBasisServiceCatalog
			confidence = ConfidenceExact
		case "derived":
			tierRank = tierDerived
			matchBasis = MatchBasisServiceCatalogDerived
			confidence = ConfidenceDerived
		default:
			continue
		}
		meta := repoMetaByID[row.RepositoryID]
		out = append(out, ownershipClaim{
			tierRank:       tierRank,
			matchBasis:     matchBasis,
			confidence:     confidence,
			repositoryID:   row.RepositoryID,
			repoSlug:       meta.repoSlug,
			repositoryName: meta.name,
			remoteURL:      meta.remoteURL,
			resource:       res,
		})
	}
	return out
}

func mergeClaimsByRepository(
	claims []ownershipClaim,
	repoMetaByID map[string]repoMetadata,
) []ownershipClaim {
	byRepo := make(map[string]ownershipClaim, len(claims))
	for _, claim := range claims {
		existing, ok := byRepo[claim.repositoryID]
		if !ok {
			claim.evidenceKinds = normalizeStrings(claim.evidenceKinds)
			enrichClaimRepoMeta(&claim, repoMetaByID)
			byRepo[claim.repositoryID] = claim
			continue
		}
		if claim.matchBasis != "" && (existing.matchBasis == "" || claim.matchBasis < existing.matchBasis) {
			existing.matchBasis = claim.matchBasis
		}
		if existing.repoSlug == "" && claim.repoSlug != "" {
			existing.repoSlug = claim.repoSlug
		}
		if existing.repositoryName == "" && claim.repositoryName != "" {
			existing.repositoryName = claim.repositoryName
		}
		if existing.remoteURL == "" && claim.remoteURL != "" {
			existing.remoteURL = claim.remoteURL
		}
		if claim.resource != nil {
			if existing.resource == nil || claim.resource.UID < existing.resource.UID {
				existing.resource = claim.resource
			}
		}
		if len(claim.evidenceKinds) > 0 {
			existing.evidenceKinds = normalizeStrings(append(existing.evidenceKinds, claim.evidenceKinds...))
		}
		enrichClaimRepoMeta(&existing, repoMetaByID)
		byRepo[claim.repositoryID] = existing
	}

	out := make([]ownershipClaim, 0, len(byRepo))
	for _, claim := range byRepo {
		out = append(out, claim)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].repositoryID < out[j].repositoryID
	})
	return out
}

func enrichClaimRepoMeta(claim *ownershipClaim, repoMetaByID map[string]repoMetadata) {
	meta, ok := repoMetaByID[claim.repositoryID]
	if !ok {
		return
	}
	if claim.repoSlug == "" {
		claim.repoSlug = meta.repoSlug
	}
	if claim.repositoryName == "" {
		claim.repositoryName = meta.name
	}
	if claim.remoteURL == "" {
		claim.remoteURL = meta.remoteURL
	}
}

func buildUnresolvedResult(
	base ResolutionResult,
	anchored []anchoredResource,
	access querycontract.RepositoryAccessFilter,
) ResolutionResult {
	// Zero cross-tenant existence oracle: for any scoped caller, a CloudResource
	// with no granted repository owner is completely indistinguishable from a
	// non-existent selector.
	if access.Scoped() || len(anchored) == 0 {
		base.Reason = ReasonNotFound
		return base
	}
	if len(anchored) == 1 {
		base.Reason = ReasonNoRepositoryOwner
		base.Resource = cloneResourceMetadata(&anchored[0].meta)
		return base
	}

	sort.Slice(anchored, func(i, j int) bool {
		if anchored[i].meta.Label != anchored[j].meta.Label {
			return anchored[i].meta.Label < anchored[j].meta.Label
		}
		return anchored[i].meta.UID < anchored[j].meta.UID
	})
	truncated := len(anchored) > MaxCandidates
	limit := len(anchored)
	if limit > MaxCandidates {
		limit = MaxCandidates
	}
	candidates := make([]Candidate, 0, limit)
	for _, item := range anchored[:limit] {
		candidates = append(candidates, Candidate{
			Resource: cloneResourceMetadata(&item.meta),
		})
	}
	base.Status = StatusAmbiguous
	base.Reason = ReasonAmbiguousResourceSelector
	base.Candidates = candidates
	base.CandidatesTruncated = truncated
	return base
}

func winningTierBasis(tierRank int, merged []ownershipClaim) string {
	switch tierRank {
	case tierTerraformStateMatch:
		return MatchBasisTerraformStateMatch
	case tierTerraformStateBackend:
		return MatchBasisTerraformStateBackend
	case tierOwningRepoID:
		return MatchBasisOwningRepoID
	case tierBuiltFrom:
		return MatchBasisBuiltFrom
	case tierServiceCatalogExact:
		return MatchBasisServiceCatalog
	case tierRepositorySelector:
		return MatchBasisRepositorySelector
	default:
		if len(merged) > 0 && merged[0].matchBasis != "" {
			return merged[0].matchBasis
		}
		return MatchBasisDerivedOwnedBy
	}
}

func singleSharedResource(claims []ownershipClaim) *ResourceMetadata {
	var shared *ResourceMetadata
	for _, claim := range claims {
		if claim.resource == nil {
			return nil
		}
		if shared == nil {
			shared = claim.resource
			continue
		}
		if shared.Label != claim.resource.Label || shared.UID != claim.resource.UID {
			return nil
		}
	}
	return shared
}

func cloneResourceMetadata(src *ResourceMetadata) *ResourceMetadata {
	if src == nil {
		return nil
	}
	copied := *src
	return &copied
}

func resourceKey(meta *ResourceMetadata) string {
	return meta.Label + "\x00" + meta.UID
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
		for _, owner := range mergeClaimsByRepository(top, nil) {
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
