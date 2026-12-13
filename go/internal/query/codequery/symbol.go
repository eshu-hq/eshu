// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"

	"github.com/eshu-hq/eshu/go/internal/query/entitysemantics"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	symbolSearchDefaultLimit = 25
	symbolSearchMaxLimit     = 200
	symbolSearchMaxOffset    = 10000

	// symbolSourceBackendContentStore labels a result produced by the batched,
	// symbol-aware SearchSymbols query (SymbolContentSearcher).
	symbolSourceBackendContentStore = "postgres_content_store"
	// symbolSourceBackendNameFallback labels a result produced by the plain
	// name-lookup fallback (SearchEntitiesByName) that runs when h.Content does
	// not satisfy SymbolContentSearcher. It is a distinct label from
	// symbolSourceBackendContentStore on purpose: the fallback answers a
	// different query (name match, not SymbolContentSearcher's MustMatchMode()
	// semantics), so a caller reading source_backend can tell which query
	// actually answered instead of seeing an identical label for both.
	symbolSourceBackendNameFallback = "postgres_content_store_name_fallback"
)

var errSymbolBackendUnavailable = errors.New("symbol lookup backend is unavailable")

type SymbolSearchRequest struct {
	Symbol      string   `json:"symbol"`
	Query       string   `json:"query"`
	RepoID      string   `json:"repo_id"`
	Language    string   `json:"language"`
	EntityType  string   `json:"entity_type"`
	EntityTypes []string `json:"entity_types"`
	MatchMode   string   `json:"match_mode"`
	Limit       int      `json:"limit"`
	Offset      int      `json:"offset"`
	// AllowedRepositoryIDs, when set, restricts a corpus-wide (RepoID == "")
	// read to the caller's granted repositories at the SQL WHERE, before the
	// LIMIT/OFFSET page boundary (#5167 filter-before-limit). It is never
	// populated from the request body: the handler fills it from the caller's
	// AuthContext grant through codeContentGrantScope. Empty leaves the read
	// unrestricted, which is what an unscoped caller wants.
	AllowedRepositoryIDs []string `json:"-"`
}

type SymbolContentSearcher interface {
	SearchSymbols(context.Context, SymbolSearchRequest) ([]EntityContent, error)
}

func (h *CodeHandler) handleSymbolSearch(w http.ResponseWriter, r *http.Request) {
	const capability = "code_search.symbol_lookup"

	var req SymbolSearchRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"symbol lookup requires a supported query profile",
			ErrorCodeUnsupportedCapability,
			capability,
			h.profile(),
			querycontract.RequiredProfile(capability),
		)
		return
	}
	if strings.TrimSpace(req.ResolvedSymbol()) == "" {
		WriteError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	if req.Limit < 0 {
		WriteError(w, http.StatusBadRequest, "limit must be >= 1")
		return
	}
	if req.Offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	if req.Offset > symbolSearchMaxOffset {
		WriteError(w, http.StatusBadRequest, "offset must be <= 10000")
		return
	}
	if _, err := req.normalizedMatchMode(); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, capability) {
		return
	}

	results, sourceBackend, truthBasis, err := h.symbolSearchResults(r.Context(), req)
	if err != nil {
		if writeCodeUnavailable(w, r, err, errSymbolBackendUnavailable, capability) {
			return
		}
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, symbolSearchFailedMessage)
		return
	}

	limit := req.normalizedLimit()
	truncated := len(results) > limit
	if truncated {
		results = results[:limit]
	}
	// Clip after the page is trimmed so the count covers the returned rows.
	clippedRows := querycontract.ClipRowsSourceCache(results)
	clippedDocstrings := querycontract.ClipRowsDocstring(results, entitysemantics.ReattachSemanticSummary)
	pageMeta := pagination.OffsetLowerBound(len(results), limit, req.Offset, truncated, "")
	var nextOffset any
	if truncated && len(results) > 0 && req.Offset+len(results) <= symbolSearchMaxOffset {
		nextOffset = req.Offset + len(results)
	} else if req.Offset+len(results) > symbolSearchMaxOffset {
		pageMeta.NextArgs = nil
	}
	data := map[string]any{
		"symbol":         req.ResolvedSymbol(),
		"query":          req.ResolvedSymbol(),
		"match_mode":     req.MustMatchMode(),
		"repo_id":        req.RepoID,
		"language":       strings.TrimSpace(req.Language),
		"entity_types":   req.NormalizedEntityTypes(),
		"limit":          limit,
		"offset":         req.Offset,
		"next_offset":    nextOffset,
		"pagination":     pageMeta,
		"results":        results,
		"count":          len(results),
		"truncated":      truncated,
		"source_backend": sourceBackend,
		"ambiguity": map[string]any{
			"ambiguous": truncated || len(results) > 1,
			"reason":    symbolAmbiguityReason(truncated, len(results)),
		},
	}
	querycontract.AddSourceCacheClipMarkers(data, clippedRows)
	querycontract.AddDocstringClipMarkers(data, clippedDocstrings)

	WriteSuccess(
		w,
		r,
		http.StatusOK,
		data,
		BuildTruthEnvelope(h.profile(), capability, truthBasis, "resolved from bounded symbol definition lookup"),
	)
}

func (h *CodeHandler) symbolSearchResults(
	ctx context.Context,
	req SymbolSearchRequest,
) ([]map[string]any, string, TruthBasis, error) {
	matchMode := req.MustMatchMode()
	// #5167 code family: symbolSearchFilters only anchored an explicit repo_id,
	// so a scoped caller who omitted one searched every tenant's symbols. Both
	// content paths below are bound from the same resolved grant; the graph path
	// already refuses an empty grant in searchGraphEntitiesWithExact.
	allowedRepositoryIDs, blocked := codeContentGrantScope(ctx, req.RepoID)
	if blocked {
		return []map[string]any{}, symbolSourceBackendContentStore, TruthBasisContentIndex, nil
	}
	probeReq := req
	probeReq.Limit = req.normalizedLimit() + 1
	probeReq.AllowedRepositoryIDs = allowedRepositoryIDs

	if h != nil && h.Content != nil {
		if searcher, ok := h.Content.(SymbolContentSearcher); ok {
			entities, err := searcher.SearchSymbols(ctx, probeReq)
			if err != nil {
				return nil, "", "", fmt.Errorf("search symbols: %w", err)
			}
			return symbolEntityResults(entities, matchMode, symbolSourceBackendContentStore), symbolSourceBackendContentStore, TruthBasisContentIndex, nil
		}
		entities, err := h.symbolNameFallbackEntities(ctx, req, allowedRepositoryIDs, req.Offset+probeReq.Limit)
		if err != nil {
			return nil, "", "", err
		}
		fallbackResults := symbolEntityResults(entities, matchMode, symbolSourceBackendNameFallback)
		if req.Offset > 0 {
			if req.Offset >= len(fallbackResults) {
				fallbackResults = []map[string]any{}
			} else {
				fallbackResults = fallbackResults[req.Offset:]
			}
		}
		return fallbackResults, symbolSourceBackendNameFallback, TruthBasisContentIndex, nil
	}

	if h == nil || h.Neo4j == nil {
		return nil, "", "", errSymbolBackendUnavailable
	}
	graphResults, err := h.searchGraphEntitiesWithExact(
		ctx,
		req.RepoID,
		req.ResolvedSymbol(),
		req.Language,
		req.Offset+probeReq.Limit,
		matchMode == "exact",
	)
	if err != nil {
		return nil, "", "", err
	}
	normalizedGraph := normalizeSymbolGraphResults(graphResults, matchMode)
	if req.Offset > 0 {
		if req.Offset >= len(normalizedGraph) {
			normalizedGraph = []map[string]any{}
		} else {
			normalizedGraph = normalizedGraph[req.Offset:]
		}
	}
	return normalizedGraph, "graph", TruthBasisAuthoritativeGraph, nil
}

// symbolNameFallbackEntities runs the plain name lookup used when h.Content
// does not satisfy SymbolContentSearcher. SearchEntitiesByName takes a single
// repository, so a corpus-wide scoped search queries the caller's granted
// repositories one at a time and never calls the all-repository content
// method -- the same shape searchEntityContentWithExact (code.go) already uses
// for POST /api/v0/code/search.
func (h *CodeHandler) symbolNameFallbackEntities(
	ctx context.Context,
	req SymbolSearchRequest,
	allowedRepositoryIDs []string,
	limit int,
) ([]EntityContent, error) {
	if req.RepoID != "" || len(allowedRepositoryIDs) == 0 {
		entities, err := h.Content.SearchEntitiesByName(ctx, req.RepoID, firstEntityType(req), req.ResolvedSymbol(), limit)
		if err != nil {
			return nil, fmt.Errorf("search symbols: %w", err)
		}
		return entities, nil
	}
	entities := make([]EntityContent, 0, limit)
	for _, repoID := range allowedRepositoryIDs {
		if len(entities) >= limit {
			break
		}
		rows, err := h.Content.SearchEntitiesByName(ctx, repoID, firstEntityType(req), req.ResolvedSymbol(), limit-len(entities))
		if err != nil {
			return nil, fmt.Errorf("search symbols: %w", err)
		}
		entities = append(entities, rows...)
	}
	return entities, nil
}

// ResolvedSymbol is named for what it returns rather than the obvious
// exported spelling of symbol: the struct already declares a Symbol field
// (json:"symbol"), and a method cannot share a name with a field on the same
// type. See #6060.
func (r SymbolSearchRequest) ResolvedSymbol() string {
	if symbol := strings.TrimSpace(r.Symbol); symbol != "" {
		return symbol
	}
	return strings.TrimSpace(r.Query)
}

func (r SymbolSearchRequest) normalizedLimit() int {
	switch {
	case r.Limit <= 0:
		return symbolSearchDefaultLimit
	case r.Limit > symbolSearchMaxLimit:
		return symbolSearchMaxLimit
	default:
		return r.Limit
	}
}

func (r SymbolSearchRequest) normalizedMatchMode() (string, error) {
	matchMode := strings.ToLower(strings.TrimSpace(r.MatchMode))
	if matchMode == "" {
		return "exact", nil
	}
	switch matchMode {
	case "exact", "fuzzy":
		return matchMode, nil
	default:
		return "", fmt.Errorf("match_mode must be exact or fuzzy")
	}
}

func (r SymbolSearchRequest) MustMatchMode() string {
	matchMode, _ := r.normalizedMatchMode()
	if matchMode == "" {
		return "exact"
	}
	return matchMode
}

func (r SymbolSearchRequest) NormalizedEntityTypes() []string {
	values := make([]string, 0, len(r.EntityTypes)+1)
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		value = taxonomy.ContentEntityTypeForResolve(value)
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	add(r.EntityType)
	for _, entityType := range r.EntityTypes {
		add(entityType)
	}
	return values
}

func firstEntityType(req SymbolSearchRequest) string {
	entityTypes := req.NormalizedEntityTypes()
	if len(entityTypes) == 0 {
		return ""
	}
	return entityTypes[0]
}

// symbolEntityResults formats entities into wire result rows. sourceBackend
// must be the label for whichever query actually produced entities
// (symbolSourceBackendContentStore or symbolSourceBackendNameFallback) --
// see those constants' doc comments for why the two callers in
// symbolSearchResults must not share one label.
func symbolEntityResults(entities []EntityContent, matchMode string, sourceBackend string) []map[string]any {
	results := make([]map[string]any, 0, len(entities))
	for index, entity := range entities {
		result := map[string]any{
			"entity_id":       entity.EntityID,
			"name":            entity.EntityName,
			"entity_name":     entity.EntityName,
			"entity_type":     entity.EntityType,
			"file_path":       entity.RelativePath,
			"relative_path":   entity.RelativePath,
			"repo_id":         entity.RepoID,
			"language":        entity.Language,
			"start_line":      entity.StartLine,
			"end_line":        entity.EndLine,
			"source_cache":    entity.SourceCache,
			"metadata":        entity.Metadata,
			"classification":  "definition",
			"match_kind":      matchMode,
			"rank":            index + 1,
			"source_backend":  sourceBackend,
			"source_handle":   symbolSourceHandle(entity.RepoID, entity.RelativePath, entity.StartLine, entity.EndLine),
			"definition_kind": entity.EntityType,
		}
		entitysemantics.AttachSemanticSummary(result)
		results = append(results, result)
	}
	return results
}

func normalizeSymbolGraphResults(rows []map[string]any, matchMode string) []map[string]any {
	results := make([]map[string]any, 0, len(rows))
	for index, row := range rows {
		result := cloneQueryAnyMap(row)
		if result["name"] == nil && result["entity_name"] != nil {
			result["name"] = result["entity_name"]
		}
		if result["entity_name"] == nil && result["name"] != nil {
			result["entity_name"] = result["name"]
		}
		filePath := StringVal(result, "file_path")
		result["classification"] = "definition"
		result["match_kind"] = matchMode
		result["rank"] = index + 1
		result["source_backend"] = "graph"
		result["source_handle"] = symbolSourceHandle(StringVal(result, "repo_id"), filePath, IntVal(result, "start_line"), IntVal(result, "end_line"))
		results = append(results, result)
	}
	return results
}

func symbolSourceHandle(repoID, path string, startLine, endLine int) map[string]any {
	return map[string]any{
		"repo_id":    repoID,
		"file_path":  path,
		"start_line": startLine,
		"end_line":   endLine,
	}
}

func symbolAmbiguityReason(truncated bool, count int) string {
	if truncated {
		return "more results are available; use offset to page"
	}
	if count > 1 {
		return "multiple definitions matched the symbol"
	}
	return ""
}
