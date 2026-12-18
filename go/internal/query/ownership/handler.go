// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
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
	// TerraformStateARNs and TerraformStateBackends drive the Leg 1b
	// Terraform-state ARN fallback (#12977): the active-state ARN index lookup
	// and the backend-ownership resolver. Either nil disables the fallback and
	// preserves the pre-#12977 leg plan with zero extra reads.
	TerraformStateARNs     reducertfstatecloud.StateARNLookup
	TerraformStateBackends *tfstatebackend.Resolver
	Profile                querycontract.QueryProfile
	Instruments            *telemetry.Instruments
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
// and CODEOWNERS declarations. The optional limit/offset window pages the
// validated selector list; both the graph and empty-grant paths resolve only
// the requested page.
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

	req, err := parseResolveRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	setResolveWindowAttributes(span, req.window)

	access := querycontract.RepositoryAccessFilterFromContext(r.Context()).WithCanonicalScopeRepositories()
	if access.Empty() {
		resp := buildEmptyGrantResponse(req.page, req.window)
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

	resp, err := h.executeBatch(queryCtx, req.page, req.trimmedPage, req.window, access)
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
	window resolveWindow,
	access querycontract.RepositoryAccessFilter,
) (ResolveResponse, error) {
	if len(rawSelectors) == 0 {
		// Past-the-end page: nothing to resolve, so no backend leg runs.
		return ResolveResponse{Results: []ResolutionResult{}, Pagination: window.metadata(0)}, nil
	}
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

	// Leg 1b: Terraform-state ARN fallback for ARN selectors Leg 1 left
	// unanchored (#12977). It merges synthetic anchors and tier-16 claims into
	// the batch maps ahead of the Leg 3/5 planning below so catalog
	// enrichment and CODEOWNERS hydration see fallback owners like graph
	// owners.
	if err := h.mergeTerraformStateFallback(ctx, trimmedSelectors, anchoredBySel, provenanceByResource, access); err != nil {
		return ResolveResponse{}, err
	}

	plan := collectRepoLookupPlan(trimmedSelectors, anchoredBySel, provenanceByResource, access)
	selectorsNeedingRepoLookup := plan.selectorsNeedingRepoLookup
	entityKeySet := plan.entityKeySet
	candidateRepoIDSet := plan.candidateRepoIDSet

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
		Pagination:      window.metadata(len(results)),
	}, nil
}

// repoLookupPlan is the Leg 3/5 read plan derived from the anchored resources
// and provenance claims: which selectors still need a direct Repository
// lookup, which entity keys the catalog batch must cover, and which granted
// candidate repositories need catalog rows for effective-owner enrichment.
type repoLookupPlan struct {
	selectorsNeedingRepoLookup []string
	entityKeySet               map[string]struct{}
	candidateRepoIDSet         map[string]struct{}
}

// collectRepoLookupPlan derives the Leg 3/5 read plan. Selectors with a
// granted exact owner (graph tiers or the Leg 1b fallback) skip both the
// direct Repository lookup and the catalog entity batch, since neither lower
// tier can outrank them.
func collectRepoLookupPlan(
	trimmedSelectors []string,
	anchoredBySel map[string][]anchoredResource,
	provenanceByResource map[string][]ownershipClaim,
	access querycontract.RepositoryAccessFilter,
) repoLookupPlan {
	plan := repoLookupPlan{
		selectorsNeedingRepoLookup: make([]string, 0, len(trimmedSelectors)),
		entityKeySet:               make(map[string]struct{}, len(trimmedSelectors)),
		candidateRepoIDSet:         make(map[string]struct{}),
	}
	seenRepoSel := make(map[string]struct{}, len(trimmedSelectors))
	for _, sel := range trimmedSelectors {
		hasExactGraphOwner := hasGrantedExactResourceOwner(anchoredBySel[sel], provenanceByResource, access)
		if !hasExactGraphOwner {
			if _, dup := seenRepoSel[sel]; !dup {
				seenRepoSel[sel] = struct{}{}
				plan.selectorsNeedingRepoLookup = append(plan.selectorsNeedingRepoLookup, sel)
			}
			plan.entityKeySet[sel] = struct{}{}
		}
		for _, res := range anchoredBySel[sel] {
			if !access.Scoped() && res.meta.Name != "" && !hasExactGraphOwner {
				plan.entityKeySet[res.meta.Name] = struct{}{}
			}
			if res.owningRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(res.owningRepoID)) {
				plan.candidateRepoIDSet[res.owningRepoID] = struct{}{}
			}
			physKey := res.meta.Label + "\x00" + res.meta.UID
			for _, claim := range provenanceByResource[physKey] {
				plan.candidateRepoIDSet[claim.repositoryID] = struct{}{}
			}
		}
	}
	return plan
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

// resolveWindow is the validated page window over the full selector list.
type resolveWindow struct {
	limit  int
	offset int
	total  int
}

// metadata reports exact offset pagination for a page of returned selectors.
// total is the full validated selector count, so the total is always exact and
// next_args advances by the number of selectors actually returned.
func (w resolveWindow) metadata(returned int) pagination.Metadata {
	return pagination.OffsetExact(returned, w.limit, w.offset, w.total, w.offset+returned < w.total, "")
}

// parsedResolveRequest is a validated request: the full selector list has been
// checked, and page/trimmedPage hold only the requested window in input order.
type parsedResolveRequest struct {
	window      resolveWindow
	page        []string
	trimmedPage []string
}

func parseResolveRequest(r *http.Request) (parsedResolveRequest, error) {
	var req ResolveRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		return parsedResolveRequest{}, err
	}
	if len(req.Resources) == 0 {
		return parsedResolveRequest{}, fmt.Errorf("resources must contain between 1 and %d selectors", MaxResources)
	}
	if len(req.Resources) > MaxResources {
		return parsedResolveRequest{}, fmt.Errorf("resources must contain at most %d selectors", MaxResources)
	}
	limit := DefaultLimit
	if req.Limit != nil {
		limit = *req.Limit
		if limit < 1 || limit > MaxLimit {
			return parsedResolveRequest{}, fmt.Errorf("limit must be between 1 and %d", MaxLimit)
		}
	}
	offset := 0
	if req.Offset != nil {
		offset = *req.Offset
		if offset < 0 {
			return parsedResolveRequest{}, errors.New("offset must be >= 0")
		}
	}
	trimmed := make([]string, len(req.Resources))
	for i, raw := range req.Resources {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return parsedResolveRequest{}, fmt.Errorf("resources[%d] must be a non-empty selector", i)
		}
		trimmed[i] = clean
	}
	total := len(req.Resources)
	start := min(offset, total)
	end := start + min(limit, total-start)
	return parsedResolveRequest{
		window:      resolveWindow{limit: limit, offset: offset, total: total},
		page:        req.Resources[start:end],
		trimmedPage: trimmed[start:end],
	}, nil
}

func buildEmptyGrantResponse(rawSelectors []string, window resolveWindow) ResolveResponse {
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
		Pagination:      window.metadata(len(results)),
	}
}
