// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	cloudResourceScopeGrantsParam             = "scope_grants"
	cloudResourceLegacyAppSyncExclusion       = "coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'"
	cloudResourceFulltextIdentifierPredicate  = "(coalesce(n.name, '') CONTAINS $name OR coalesce(n.resource_id, '') CONTAINS $name OR coalesce(n.arn, '') CONTAINS $name OR coalesce(n.uid, '') CONTAINS $name OR coalesce(n.id, '') CONTAINS $name)"
	cloudResourceFulltextFallbackEvent        = "query.cloud_resource_resolve.fulltext_fallback"
	spanAttrCloudResourceFulltextDegraded     = "eshu.cloud_resource_resolve.fulltext_degraded"
	spanAttrCloudResourceFulltextFailureClass = "eshu.cloud_resource_resolve.fulltext_failure_class"
	internalMatchTierKey                      = "_match_tier"

	cloudResourceTierExact    = 0
	cloudResourceTierPrefix   = 1
	cloudResourceTierFulltext = 2
)

var (
	errCloudResourceGraphUnavailable = errors.New("authoritative graph cloud resource resolution is unavailable")

	cloudResourceExactProperties = []string{
		"uid",
		"arn",
		"resource_id",
		"name",
	}

	cloudResourcePrefixProperties = []string{
		"name",
		"resource_id",
		"arn",
		"uid",
	}
)

type cloudResourceCandidate struct {
	id   string
	name string
	tier int
	row  map[string]any
}

func (h *Handler) writeCloudResourceEntityResolution(
	w http.ResponseWriter,
	r *http.Request,
	req ResolveRequest,
	limit int,
) bool {
	if !strings.EqualFold(strings.TrimSpace(req.Type), "cloud_resource") {
		return false
	}

	entities, err := h.ResolveCloudResourceEntities(r.Context(), req.Name, req.RepoID, resolveEntityFetchWindow(req.Offset, limit)+1)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, "code_search.exact_symbol") {
			return true
		}
		if unavailableSentinel(r.Context(), err, errCloudResourceGraphUnavailable) {
			querycontract.WriteError(w, http.StatusServiceUnavailable, errCloudResourceGraphUnavailable.Error())
			return true
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resolveCloudResourceEntitiesFailedMessage)
		return true
	}

	entities, truncated := sliceResolvedEntityPage(entities, limit, req.Offset)
	if entities == nil {
		entities = []map[string]any{}
	}
	querycontract.WriteSuccess(
		w,
		r,
		http.StatusOK,
		resolvedEntityResponse(entities, limit, req.Offset, truncated),
		cloudResourceEntityResolveTruthEnvelope(h.profile()),
	)
	return true
}

func cloudResourceEntityResolveTruthEnvelope(profile querycontract.QueryProfile) *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(
		profile,
		"code_search.exact_symbol",
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved cloud resource by exact or prefix identifier from the authoritative graph",
	)
}

// ResolveCloudResourceEntities resolves CloudResource nodes from the graph
// using indexed single-label seeks (exact uid/arn/resource_id/name first, then
// bounded prefix name/resource_id/arn/uid fallback and optional fulltext fallback
// when the trimmed query has at least 3 runes and fewer than limit rows were
// found), ordered deterministically by match tier, name, and canonical id.
func (h *Handler) ResolveCloudResourceEntities(
	ctx context.Context,
	name string,
	repoID string,
	limit int,
) ([]map[string]any, error) {
	return h.resolveCloudResourceCandidates(ctx, name, repoID, limit, false)
}

func (h *Handler) resolveCloudResourceCandidates(
	ctx context.Context,
	name string,
	repoID string,
	limit int,
	includeMatchTier bool,
) ([]map[string]any, error) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return []map[string]any{}, nil
	}
	if repoID != "" && access.Scoped() && !access.AllowsRepositoryID(repoID) {
		return []map[string]any{}, nil
	}
	if h == nil || h.Neo4j == nil {
		return nil, errCloudResourceGraphUnavailable
	}
	if repoID == "" && access.Scoped() {
		h.recordScopeGrantInlineCapped(ctx, access, "resolve_cloud_resource")
	}

	if limit < 0 {
		limit = 0
	}

	scopeClause, params := BuildCloudResourceScopePredicate(repoID, access, h.GraphBackend)
	params["name"] = name
	params["limit"] = limit

	byID := make(map[string]*cloudResourceCandidate)
	candidates := make([]*cloudResourceCandidate, 0, limit)
	addRows := func(rows []map[string]any, tier int) {
		for _, row := range rows {
			entityMap, id, displayName := shapeCloudResourceRow(row)
			if id == "" {
				continue
			}
			if existing, ok := byID[id]; ok {
				if tier < existing.tier {
					existing.tier = tier
				}
				continue
			}
			cand := &cloudResourceCandidate{
				id:   id,
				name: displayName,
				tier: tier,
				row:  entityMap,
			}
			byID[id] = cand
			candidates = append(candidates, cand)
		}
	}

	for _, prop := range cloudResourceExactProperties {
		cypher := BuildCloudResourceSeekQuery(prop, "=", scopeClause)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return nil, fmt.Errorf("query cloud resources (exact): %w", err)
		}
		addRows(rows, cloudResourceTierExact)
	}

	trimmed := strings.TrimSpace(name)
	allowPrefixAndFulltext := len([]rune(trimmed)) >= resolveNameFirstMinNameLength

	if allowPrefixAndFulltext && (limit <= 0 || len(candidates) < limit) {
		for _, prop := range cloudResourcePrefixProperties {
			cypher := BuildCloudResourceSeekQuery(prop, "STARTS WITH", scopeClause)
			rows, err := h.Neo4j.Run(ctx, cypher, params)
			if err != nil {
				return nil, fmt.Errorf("query cloud resources (prefix): %w", err)
			}
			addRows(rows, cloudResourceTierPrefix)
		}
	}

	if allowPrefixAndFulltext && (limit <= 0 || len(candidates) < limit) && h.canUseCloudResourceFulltext(name) {
		ftCypher, ftParams := buildCloudResourceFulltextQuery(name, scopeClause, params)
		rows, err := h.Neo4j.Run(ctx, ftCypher, ftParams)
		if err != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("query cloud resources (fulltext): %w", err)
			}
			h.recordCloudResourceFulltextFallbackDegraded(ctx, err, len(candidates))
		} else {
			addRows(rows, cloudResourceTierFulltext)
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].tier != candidates[j].tier {
			return candidates[i].tier < candidates[j].tier
		}
		if candidates[i].name != candidates[j].name {
			return candidates[i].name < candidates[j].name
		}
		return candidates[i].id < candidates[j].id
	})

	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	entities := make([]map[string]any, 0, len(candidates))
	for _, cand := range candidates {
		if includeMatchTier {
			cand.row[internalMatchTierKey] = cand.tier
		}
		entities = append(entities, cand.row)
	}
	if err := h.hydrateCloudResourceRepoNames(ctx, entities, access); err != nil {
		return nil, err
	}
	return entities, nil
}

func (h *Handler) recordCloudResourceFulltextFallbackDegraded(
	ctx context.Context,
	err error,
	indexedCandidates int,
) {
	classified := querycontract.ClassifyBoundedGraphReadError(ctx, err)
	failureClass := "graph_read_error"
	switch {
	case errors.Is(classified, querycontract.ErrGraphReadDeadline):
		failureClass = "deadline"
	case errors.Is(classified, querycontract.ErrGraphUnavailable):
		failureClass = "graph_unavailable"
	}
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.Bool(spanAttrCloudResourceFulltextDegraded, true),
		attribute.String(spanAttrCloudResourceFulltextFailureClass, failureClass),
	)
	span.AddEvent(cloudResourceFulltextFallbackEvent,
		trace.WithAttributes(attribute.String(telemetry.LogKeyFailureClass, failureClass)))
	if h != nil && h.Logger != nil {
		h.Logger.WarnContext(
			ctx,
			"cloud resource fulltext fallback failed; keeping indexed results",
			telemetry.EventAttr(cloudResourceFulltextFallbackEvent),
			telemetry.PhaseAttr(telemetry.PhaseQuery),
			telemetry.FailureClassAttr(failureClass),
			slog.Int("indexed_candidates", indexedCandidates),
		)
	}
}

func (h *Handler) canUseCloudResourceFulltext(name string) bool {
	if h == nil || h.GraphBackend != querycontract.GraphBackendNeo4j || h.InfraSearchKey == nil || h.InfraSearchKey.Readiness == nil {
		return false
	}
	path, _ := fulltext.Select(h.InfraSearchKey.Enabled, true, name, h.InfraSearchKey.Readiness.Current())
	return path == fulltext.PathFulltext
}

// BuildCloudResourceScopePredicate renders the repository/access scope filter
// clause and bound parameters for CloudResource resolution. Exported for
// queryplan production-binding tests that pin builder bytes.
func BuildCloudResourceScopePredicate(
	repoID string,
	access querycontract.RepositoryAccessFilter,
	backend querycontract.GraphBackend,
) (string, map[string]any) {
	params := map[string]any{}
	switch {
	case repoID != "":
		params["repo_id"] = repoID
		if backend == querycontract.GraphBackendNeo4j {
			return "(EXISTS { MATCH (n)<-[:USES]-(scopeUsesInstance:WorkloadInstance) WHERE scopeUsesInstance.repo_id = $repo_id } OR n.repo_id = $repo_id)", params
		}
		return "((n)<-[:USES]-(:WorkloadInstance {repo_id:$repo_id}) OR n.repo_id = $repo_id)", params
	case access.Scoped():
		scalars, _ := access.ScopeGrantInlineScalars()
		if backend == querycontract.GraphBackendNeo4j {
			params["allowed_repository_ids"] = append([]string{}, access.AllowedRepositoryIDs...)
			params["allowed_scope_ids"] = append([]string{}, access.AllowedScopeIDs...)
			params[cloudResourceScopeGrantsParam] = append([]string{}, scalars...)
			return "(n.repo_id IN $allowed_repository_ids OR n.repo_id IN $allowed_scope_ids OR EXISTS { MATCH (n)<-[:USES]-(scopeUsesInstance:WorkloadInstance) WHERE scopeUsesInstance.repo_id IN $" + cloudResourceScopeGrantsParam + " })", params
		}
		params = access.GraphParams(params)
		querycontract.BindScopeGrantInlineScalars(params, scalars)
		disjuncts := []string{
			"n.repo_id IN $allowed_repository_ids",
			"n.repo_id IN $allowed_scope_ids",
		}
		if uses := querycontract.ScopeGrantInlineMapDisjunction("n", querycontract.ScopeHopInbound, "USES", "WorkloadInstance", "repo_id", scalars); uses != "" {
			disjuncts = append(disjuncts, uses)
		}
		return "(" + strings.Join(disjuncts, " OR ") + ")", params
	default:
		return "", params
	}
}

const cloudResourceReturnProjection = `RETURN coalesce(n.uid, n.id) AS id,
       coalesce(n.name, '') AS name,
       coalesce(n.resource_id, '') AS resource_id,
       coalesce(n.arn, '') AS arn,
       coalesce(n.resource_type, '') AS resource_type,
       coalesce(n.data_type, '') AS data_type,
       coalesce(n.provider, '') AS provider,
       coalesce(n.source_system, '') AS source_system,
       coalesce(n.account_id, '') AS account_id,
       coalesce(n.region, '') AS region,
       coalesce(n.environment, '') AS environment,
       coalesce(n.repo_id, '') AS repo_id`

func cloudResourceReturnClause(orderBy string) string {
	return cloudResourceReturnProjection + "\nORDER BY " + orderBy + "\nLIMIT $limit"
}

// BuildCloudResourceSeekQuery renders an indexed single-label CloudResource
// exact or prefix lookup Cypher statement for property, operator ("=" or
// "STARTS WITH"), and optional scopeClause, ordered by n.<property> ASC so
// Neo4j satisfies LIMIT from the backing RANGE index without Sort/Top.
// Exported for queryplan production-binding tests that pin builder bytes.
func BuildCloudResourceSeekQuery(property, operator, scopeClause string) string {
	switch property {
	case "name", "resource_id", "arn", "uid":
	default:
		panic(fmt.Sprintf("unsupported CloudResource seek property %q", property))
	}
	switch operator {
	case "=", "STARTS WITH":
	default:
		panic(fmt.Sprintf("unsupported CloudResource seek operator %q", operator))
	}
	where := []string{"n." + property + " " + operator + " $name", cloudResourceLegacyAppSyncExclusion}
	if scopeClause != "" {
		where = append(where, scopeClause)
	}
	return "MATCH (n:CloudResource)\nWHERE " + strings.Join(where, " AND ") + "\n" + cloudResourceReturnClause("n."+property+" ASC")
}

func buildCloudResourceFulltextQuery(name, scopeClause string, baseParams map[string]any) (string, map[string]any) {
	where := []string{"n:CloudResource", cloudResourceFulltextIdentifierPredicate, cloudResourceLegacyAppSyncExclusion}
	if scopeClause != "" {
		where = append(where, scopeClause)
	}
	cypher := "CALL db.index.fulltext.queryNodes('" + graph.InfraSearchKeyIndexName + "', $" + fulltext.LuceneParam + ") YIELD node AS n, score\n" +
		"WITH n, score\nWHERE " + strings.Join(where, " AND ") + "\n" +
		cloudResourceReturnClause("score DESC, coalesce(n.uid, n.id) ASC")
	params := make(map[string]any, len(baseParams)+1)
	for k, v := range baseParams {
		params[k] = v
	}
	params[fulltext.LuceneParam] = fulltext.Lucene(name)
	return cypher, params
}

func shapeCloudResourceRow(row map[string]any) (map[string]any, string, string) {
	id := querycontract.StringVal(row, "id")
	if id == "" {
		return nil, "", ""
	}
	resourceID := querycontract.StringVal(row, "resource_id")
	arn := querycontract.StringVal(row, "arn")
	displayName := firstNonEmpty(querycontract.StringVal(row, "name"), resourceID, arn, id)
	resourceType := firstNonEmpty(querycontract.StringVal(row, "resource_type"), querycontract.StringVal(row, "data_type"))
	provider := firstNonEmpty(querycontract.StringVal(row, "provider"), querycontract.StringVal(row, "source_system"))

	entity := map[string]any{
		"id":     id,
		"labels": []string{"CloudResource"},
		"kind":   nameFirstKindCloudResource,
		"name":   displayName,
		"next_selector": map[string]any{
			"argument": "resource_id",
			"value":    id,
		},
	}
	setOptionalString(entity, "resource_id", resourceID)
	setOptionalString(entity, "arn", arn)
	setOptionalString(entity, "resource_type", resourceType)
	setOptionalString(entity, "provider", provider)
	setOptionalString(entity, "account_id", querycontract.StringVal(row, "account_id"))
	setOptionalString(entity, "region", querycontract.StringVal(row, "region"))
	setOptionalString(entity, "environment", querycontract.StringVal(row, "environment"))
	setOptionalString(entity, "repo_id", querycontract.StringVal(row, "repo_id"))
	setOptionalString(entity, "repo_name", querycontract.StringVal(row, "repo_name"))
	return entity, id, displayName
}

func (h *Handler) hydrateCloudResourceRepoNames(
	ctx context.Context,
	entities []map[string]any,
	access querycontract.RepositoryAccessFilter,
) error {
	repoIDs := make([]string, 0, len(entities))
	for _, entity := range entities {
		if repoID := stringField(entity, "repo_id"); repoID != "" && stringField(entity, "repo_name") == "" {
			repoIDs = append(repoIDs, repoID)
		}
	}
	repoIDs = querycontract.UniqueSortedStrings(repoIDs)
	if len(repoIDs) == 0 {
		return nil
	}
	cypher, params := BuildHydrateResolvedWorkloadRepoNamesQuery(repoIDs, access)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return fmt.Errorf("hydrate cloud resource repository names: %w", err)
	}
	names := make(map[string]string, len(rows))
	for _, row := range rows {
		if name := querycontract.StringVal(row, "repo_name"); name != "" {
			names[querycontract.StringVal(row, "repo_id")] = name
		}
	}
	for _, entity := range entities {
		if stringField(entity, "repo_name") == "" {
			if repoName := names[stringField(entity, "repo_id")]; repoName != "" {
				entity["repo_name"] = repoName
			}
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func setOptionalString(m map[string]any, key, value string) {
	if value != "" {
		m[key] = value
	}
}
