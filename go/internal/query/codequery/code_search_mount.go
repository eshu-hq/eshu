// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
)

// CodeSearchDeps carries the narrow dependency surface the
// POST /api/v0/code/search and POST /api/v0/code/symbols/search routes
// need: the graph and content readers plus the profile context the shared
// CodeHandler threads through them, and the hybrid ranker the search route
// consults. It is the upstream seam for the search extraction (eshu-hq/
// eshu-api#393 for search, eshu-hq/eshu-api#396 for symbol search;
// Refs eshu#9669): callers mount one route without inheriting the rest of
// the CodeHandler surface.
type CodeSearchDeps struct {
	Neo4j   GraphQuery
	Content ContentStore
	Profile QueryProfile
	// HybridRanker, when set, reorders content-search results by fused
	// BM25+vector relevance using the shipped local embedder. It is
	// optional: nil serves the lexical content order unchanged exactly
	// as core does when the ranker is unset (handler.go handleSearch
	// nil-check; the rank-walk lane asserts the scorer only when one is
	// configured). The symbol route never consults it.
	HybridRanker codemodel.CodeResultReranker
}

// MountCodeSearch registers ONLY the POST /api/v0/code/search route on mux
// through the existing handleSearch handler built from deps. It is the
// upstream seam for the search extraction (eshu-hq/eshu-api#393; Refs
// eshu#9669): callers mount one route without inheriting the rest of the
// CodeHandler surface. An empty Profile defaults to production; any other
// value passes through to the handler's own profile normalization
// unchanged. A nil mux registers nothing and returns an error.
func MountCodeSearch(mux *http.ServeMux, deps CodeSearchDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeSearch requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:        deps.Neo4j,
		Content:      deps.Content,
		Profile:      profile,
		HybridRanker: deps.HybridRanker,
	}
	mux.HandleFunc("POST /api/v0/code/search", handler.handleSearch)
	return nil
}

// MountCodeSymbolSearch registers ONLY the POST /api/v0/code/symbols/search
// route on mux through the existing handleSymbolSearch handler built from
// deps. It is the upstream seam for the symbol-search extraction
// (eshu-hq/eshu-api#396; Refs eshu#9669): callers mount one route without
// inheriting the rest of the CodeHandler surface. Content stays the
// optional-upgrade read the handler asserts itself: a store satisfying
// SymbolContentSearcher answers the symbol-aware query, any other store
// falls back to the plain name lookup, and nil readers keep the staying
// fail-closed 503. An empty Profile defaults to production; any other value
// passes through to the handler's own profile normalization unchanged. A
// nil mux registers nothing and returns an error.
func MountCodeSymbolSearch(mux *http.ServeMux, deps CodeSearchDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeSymbolSearch requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:        deps.Neo4j,
		Content:      deps.Content,
		Profile:      profile,
		HybridRanker: deps.HybridRanker,
	}
	mux.HandleFunc("POST /api/v0/code/symbols/search", handler.handleSymbolSearch)
	return nil
}
