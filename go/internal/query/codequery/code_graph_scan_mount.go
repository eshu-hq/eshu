// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeGraphScanDeps is the single narrow dependency surface for the four
// graph-scan route mounts (bundles, complexity, quality-inspect,
// imports-investigate): the bounded graph and content read ports plus the
// query profile context the shared CodeHandler threads through them. It is
// the union of the CodeHandler fields the four handlers read: Neo4j for the
// bounded graph read every route issues (handleSearchBundles in
// registry_bundles.go, the complexity builders in complexity_queries.go,
// quality.Inspect in inspection.go, the imports leaf dispatch in
// import_dependencies.go); Content for the repository-selector resolution
// the complexity, quality-inspect, and imports routes pass through
// (applyRepositorySelectorForCapability in repository_selector.go, which
// reads both h.Neo4j and h.Content — bundles never runs the selector, so
// Content is inert there) and for the complexity entity-branch enrichment
// (complexity_queries.go through contentStoreOf in result_enrichment.go);
// and Profile for the truth envelope and the quality/imports capability
// gates. Nil-Neo4j behavior is staying per-route handler behavior, not a
// mount guarantee: quality keeps its fail-closed 500 and imports its 503,
// while bundles and complexity dispatch on the graph reader without a nil
// guard, exactly as through the direct CodeHandler mount. For
// eshu-hq/eshu-api #371, #375, #387, #389. Refs eshu#9669.
type CodeGraphScanDeps struct {
	Neo4j   GraphQuery
	Content ContentStore
	Profile QueryProfile
}

// MountCodeBundles registers ONLY the POST /api/v0/code/bundles route on
// mux through the existing handleSearchBundles handler built from deps. It
// is the upstream seam for the bundles extraction: callers mount one route
// without inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the handler's
// own profile normalization unchanged. A nil mux registers nothing and
// returns an error. For eshu-hq/eshu-api#371, #375, #387, #389. Refs
// eshu#9669.
func MountCodeBundles(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeBundles requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Content: deps.Content,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/bundles", handler.handleSearchBundles)
	return nil
}

// MountCodeComplexity registers ONLY the POST /api/v0/code/complexity
// route on mux through the existing handleComplexity handler built from
// deps. It is the upstream seam for the complexity extraction: callers
// mount one route without inheriting the rest of the CodeHandler surface.
// An empty Profile defaults to production; any other value passes through
// to the handler's own profile normalization unchanged. A nil mux
// registers nothing and returns an error. For eshu-hq/eshu-api#371, #375,
// #387, #389. Refs eshu#9669.
func MountCodeComplexity(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeComplexity requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Content: deps.Content,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/complexity", handler.handleComplexity)
	return nil
}

// MountCodeQualityInspect registers ONLY the POST
// /api/v0/code/quality/inspect route on mux through the existing
// handleCodeQualityInspection handler built from deps. It is the upstream
// seam for the quality-inspect extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile defaults
// to production; any other value passes through to the handler's own
// profile normalization unchanged. A nil mux registers nothing and returns
// an error. For eshu-hq/eshu-api#371, #375, #387, #389. Refs eshu#9669.
func MountCodeQualityInspect(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeQualityInspect requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Content: deps.Content,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/quality/inspect", handler.handleCodeQualityInspection)
	return nil
}

// MountCodeImportsInvestigate registers ONLY the POST
// /api/v0/code/imports/investigate route on mux through the existing
// handleImportDependencyInvestigation handler built from deps. It is the
// upstream seam for the imports-investigate extraction: callers mount one
// route without inheriting the rest of the CodeHandler surface. An empty
// Profile defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error. For eshu-hq/eshu-api#371, #375, #387, #389.
// Refs eshu#9669.
func MountCodeImportsInvestigate(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeImportsInvestigate requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Content: deps.Content,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/imports/investigate", handler.handleImportDependencyInvestigation)
	return nil
}
