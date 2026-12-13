// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	resolveRoute         = "POST /api/v0/ownership/resolve"
	resolveReadTimeout   = 15 * time.Second
	resolveFailedMessage = "resource ownership resolution failed"
)

// Handler serves POST /api/v0/ownership/resolve.
type Handler struct {
	Neo4j        querycontract.GraphQuery
	Content      querycontract.ContentStore
	Correlations querycontract.ServiceCatalogCorrelationStore
	Profile      querycontract.QueryProfile
	Instruments  *telemetry.Instruments
}

// Mount registers the resource ownership resolution route on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/ownership/resolve", h.Resolve)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

// Resolve serves POST /api/v0/ownership/resolve: a bounded batch resolution of
// 1..100 cloud/OCI resource or repository selectors to owning Git repositories
// and CODEOWNERS declarations.
func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryOwnershipResolve, resolveRoute, Capability)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), Capability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"resource ownership resolution requires authoritative graph mode",
			querycontract.ErrorCodeUnsupportedCapability,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	req, trimmedSelectors, err := parseResolveRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context()).WithCanonicalScopeRepositories()
	if access.Empty() {
		resp := buildEmptyGrantResponse(req.Resources)
		span.SetAttributes(
			attribute.Int("eshu.ownership.requested", resp.Count),
			attribute.Int("eshu.ownership.resolved", resp.ResolvedCount),
			attribute.Int("eshu.ownership.ambiguous", resp.AmbiguousCount),
			attribute.Int("eshu.ownership.unresolved", resp.UnresolvedCount),
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(),
			Capability,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		))
		return
	}

	if h.Neo4j == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"resource ownership resolution requires the authoritative graph",
			querycontract.ErrorCodeBackendUnavailable,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), resolveReadTimeout)
	defer cancel()

	resp, err := h.executeBatch(queryCtx, req.Resources, trimmedSelectors, access)
	if err != nil {
		err = querycontract.ClassifyBoundedGraphReadError(queryCtx, err)
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resolveFailedMessage)
		return
	}

	span.SetAttributes(
		attribute.Int("eshu.ownership.requested", resp.Count),
		attribute.Int("eshu.ownership.resolved", resp.ResolvedCount),
		attribute.Int("eshu.ownership.ambiguous", resp.AmbiguousCount),
		attribute.Int("eshu.ownership.unresolved", resp.UnresolvedCount),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved batched resource-to-repository ownership and CODEOWNERS declarations using strict exact-over-derived precedence",
	))
}

func (h *Handler) executeBatch(
	ctx context.Context,
	rawSelectors []string,
	trimmedSelectors []string,
	access querycontract.RepositoryAccessFilter,
) (ResolveResponse, error) {
	// Leg 1: Batched indexed CloudResource + OciRegistryRepository anchor lookup.
	lookupKeys, targetByKey := buildAnchorLookupKeys(trimmedSelectors)
	anchorCypher, anchorParams := AnchorCloudResourcesCypher(lookupKeys, anchorBranchLimit, anchorTotalLimit)
	anchorRows, err := h.Neo4j.Run(ctx, anchorCypher, anchorParams)
	if err != nil {
		return ResolveResponse{}, fmt.Errorf("anchor cloud resources: %w", err)
	}
	anchoredBySel, cloudUIDs, ociUIDs := decodeAnchoredResources(anchorRows, targetByKey)

	// Leg 2: Batched CloudResource / OciRegistryRepository -> Repository provenance.
	provenanceByResource := map[string][]ownershipClaim{}
	if len(cloudUIDs) > 0 || len(ociUIDs) > 0 {
		provCypher, provParams := CloudResourceProvenanceCypher(cloudUIDs, ociUIDs, provenanceRowLimit)
		provRows, err := h.Neo4j.Run(ctx, provCypher, provParams)
		if err != nil {
			return ResolveResponse{}, fmt.Errorf("resolve cloud resource provenance: %w", err)
		}
		provenanceByResource = decodeProvenanceClaims(provRows, access)
	}

	// Collect selectors that need Tier 5 direct Repository lookup and entity keys
	// + granted candidate repo IDs for Leg 5 Postgres service-catalog batching.
	selectorsNeedingRepoLookup := make([]string, 0, len(trimmedSelectors))
	seenRepoSel := make(map[string]struct{}, len(trimmedSelectors))
	entityKeySet := make(map[string]struct{}, len(trimmedSelectors))
	candidateRepoIDSet := make(map[string]struct{})

	for _, sel := range trimmedSelectors {
		hasExactGraphOwner := hasGrantedExactResourceOwner(anchoredBySel[sel], provenanceByResource, access)
		if !hasExactGraphOwner {
			if _, dup := seenRepoSel[sel]; !dup {
				seenRepoSel[sel] = struct{}{}
				selectorsNeedingRepoLookup = append(selectorsNeedingRepoLookup, sel)
			}
			entityKeySet[sel] = struct{}{}
		}
		for _, res := range anchoredBySel[sel] {
			if !access.Scoped() && res.meta.Name != "" && !hasExactGraphOwner {
				entityKeySet[res.meta.Name] = struct{}{}
			}
			if res.owningRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(res.owningRepoID)) {
				candidateRepoIDSet[res.owningRepoID] = struct{}{}
			}
			physKey := res.meta.Label + "\x00" + res.meta.UID
			for _, claim := range provenanceByResource[physKey] {
				candidateRepoIDSet[claim.repositoryID] = struct{}{}
			}
		}
	}

	// Leg 3: Batched direct Repository selector match (1 ContentStore read or 1 Neo4j query).
	repoMatchesBySel, repoMetaByID, err := h.loadRepositorySelectors(ctx, selectorsNeedingRepoLookup, access)
	if err != nil {
		return ResolveResponse{}, err
	}
	for _, matches := range repoMatchesBySel {
		for _, match := range matches {
			if match.RepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(match.RepoID)) {
				candidateRepoIDSet[match.RepoID] = struct{}{}
			}
		}
	}

	// Leg 5: Batched Postgres service-catalog correlations (1 query for Tier 4
	// exact + Tier 6 derived ownership AND effective_owner enrichment).
	catalogByKey, catalogByRepo, err := h.loadServiceCatalogCorrelations(
		ctx,
		sortedKeys(entityKeySet),
		sortedKeys(candidateRepoIDSet),
		access,
	)
	if err != nil {
		return ResolveResponse{}, err
	}

	// Evaluate strict 6-tier precedence per selector in input order.
	results := make([]ResolutionResult, len(rawSelectors))
	resolvedRepoIDs := make([]string, 0, len(rawSelectors))
	for i, rawSel := range rawSelectors {
		trimmed := trimmedSelectors[i]
		item := resolveSelector(
			rawSel,
			trimmed,
			anchoredBySel[trimmed],
			provenanceByResource,
			repoMatchesBySel[trimmed],
			repoMetaByID,
			catalogByKey,
			access,
		)
		results[i] = item
		if item.Status == StatusResolved && item.RepositoryID != "" {
			resolvedRepoIDs = append(resolvedRepoIDs, item.RepositoryID)
		}
	}

	// Leg 4: Batched Repository + DECLARES_CODEOWNER hydration for granted resolved repos.
	hydratedByRepo, err := h.hydrateCodeowners(ctx, resolvedRepoIDs)
	if err != nil {
		return ResolveResponse{}, err
	}

	var resolvedCount, ambiguousCount, unresolvedCount int
	for i := range results {
		item := &results[i]
		if item.Status == StatusResolved && item.RepositoryID != "" {
			if hydrated, ok := hydratedByRepo[item.RepositoryID]; ok {
				item.DefaultCodeowners = hydrated.summary.EffectiveDefaultOwners()
				item.PathOverrideOwners = hydrated.summary.PathOverrideOwners
				item.HasCodeowners = hydrated.summary.HasCodeowners
				item.CodeownersTruncated = hydrated.truncated
				if item.RepoSlug == "" {
					item.RepoSlug = resolveRepoSlug(hydrated.meta.repoSlug, hydrated.meta.remoteURL)
				}
				if item.RepositoryName == "" {
					item.RepositoryName = hydrated.meta.name
				}
			}
			if corr, ok := catalogByRepo[item.RepositoryID]; ok && corr.OwnerRef != "" {
				item.EffectiveOwner = &codeowners.EffectiveRepositoryOwner{
					OwnerRef: corr.OwnerRef,
					Source:   codeowners.EffectiveOwnerSourceServiceCatalog,
				}
			} else if len(item.DefaultCodeowners) > 0 {
				item.EffectiveOwner = &codeowners.EffectiveRepositoryOwner{
					OwnerRef: item.DefaultCodeowners[0],
					Source:   codeowners.EffectiveOwnerSourceCodeowners,
				}
			}
		}
		switch item.Status {
		case StatusResolved:
			resolvedCount++
		case StatusAmbiguous:
			ambiguousCount++
		default:
			unresolvedCount++
		}
	}

	return ResolveResponse{
		Results:         results,
		Count:           len(results),
		ResolvedCount:   resolvedCount,
		AmbiguousCount:  ambiguousCount,
		UnresolvedCount: unresolvedCount,
		Pagination:      pagination.OffsetExact(len(results), MaxResources, 0, len(results), false, ""),
	}, nil
}

func hasGrantedExactResourceOwner(
	anchored []anchoredResource,
	provenanceByResource map[string][]ownershipClaim,
	access querycontract.RepositoryAccessFilter,
) bool {
	for _, res := range anchored {
		if res.owningRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(res.owningRepoID)) {
			return true
		}
		physKey := res.meta.Label + "\x00" + res.meta.UID
		for _, claim := range provenanceByResource[physKey] {
			if claim.tierRank < tierServiceCatalogExact {
				return true
			}
		}
	}
	return false
}

func parseResolveRequest(r *http.Request) (ResolveRequest, []string, error) {
	var req ResolveRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		return ResolveRequest{}, nil, err
	}
	if len(req.Resources) == 0 {
		return ResolveRequest{}, nil, fmt.Errorf("resources must contain between 1 and %d selectors", MaxResources)
	}
	if len(req.Resources) > MaxResources {
		return ResolveRequest{}, nil, fmt.Errorf("resources must contain at most %d selectors", MaxResources)
	}
	trimmed := make([]string, len(req.Resources))
	for i, raw := range req.Resources {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return ResolveRequest{}, nil, fmt.Errorf("resources[%d] must be a non-empty selector", i)
		}
		trimmed[i] = clean
	}
	return req, trimmed, nil
}

func buildEmptyGrantResponse(rawSelectors []string) ResolveResponse {
	results := make([]ResolutionResult, len(rawSelectors))
	for i, rawSel := range rawSelectors {
		results[i] = ResolutionResult{
			Selector:           rawSel,
			Status:             StatusUnresolved,
			Reason:             ReasonNotFound,
			DefaultCodeowners:  []string{},
			PathOverrideOwners: []codeowners.PathOverrideRow{},
			HasCodeowners:      false,
		}
	}
	return ResolveResponse{
		Results:         results,
		Count:           len(results),
		UnresolvedCount: len(results),
		Pagination:      pagination.OffsetExact(len(results), MaxResources, 0, len(results), false, ""),
	}
}
