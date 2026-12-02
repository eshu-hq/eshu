// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeDeadCodeDeps carries the narrow dependency surface the three
// dead-code route mounts need: the content read port plus the graph and
// profile context the shared CodeHandler threads through them. It mirrors
// exactly what deadAnalyzer reads (analyzer.go): Content and Neo4j as the
// Analyzer's Content and Graph, and Profile as its Profile via the
// handler's own profile normalization. The two queryplan-pinned row readers
// behind the Analyzer stay on the shared handler: deadCodeCandidateRows
// type-asserts this same Content to deadCodeCandidateContentStore before
// falling back to this same Neo4j, and deadCodeResultsWithGraphIncomingEdges
// probes this same Neo4j.
//
// No upstream code_*_read_admission.go pin covers dead-code, and this seam
// invents none: the mount carries the Analyzer's existing
// Content+Graph+Profile surface unchanged, so the staying admission and
// grant behavior applies exactly as on the direct CodeHandler mount.
//
// Upstream seams for eshu-hq/eshu-api#377 (dead-code), #378
// (dead-code/cross-repo), and #379 (dead-code/investigate).
// Refs eshu#9669.
type CodeDeadCodeDeps struct {
	Content ContentStore
	Neo4j   GraphQuery
	Profile QueryProfile
}

// MountCodeDeadCode registers ONLY the POST /api/v0/code/dead-code route on
// mux through the existing handleDeadCode handler built from deps. It is the
// upstream seam for the dead-code extraction (eshu-hq/eshu-api#377): callers
// mount one route without inheriting the rest of the CodeHandler surface.
// An empty Profile defaults to production; any other value passes through
// to the handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeDeadCode(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDeadCode requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Content: deps.Content,
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/dead-code", handler.handleDeadCode)
	return nil
}

// MountCodeDeadCodeCrossRepo registers ONLY the
// POST /api/v0/code/dead-code/cross-repo route on mux through the existing
// handleCrossRepoDeadCode handler built from deps. It is the upstream seam
// for the cross-repo dead-code extraction (eshu-hq/eshu-api#378): callers
// mount one route without inheriting the rest of the CodeHandler surface.
// An empty Profile defaults to production; any other value passes through
// to the handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeDeadCodeCrossRepo(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDeadCodeCrossRepo requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Content: deps.Content,
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/dead-code/cross-repo", handler.handleCrossRepoDeadCode)
	return nil
}

// MountCodeDeadCodeInvestigate registers ONLY the
// POST /api/v0/code/dead-code/investigate route on mux through the existing
// handleDeadCodeInvestigation handler built from deps. It is the upstream
// seam for the dead-code investigation extraction
// (eshu-hq/eshu-api#379): callers mount one route without inheriting the
// rest of the CodeHandler surface. An empty Profile defaults to production;
// any other value passes through to the handler's own profile normalization
// unchanged. A nil mux registers nothing and returns an error.
func MountCodeDeadCodeInvestigate(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDeadCodeInvestigate requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Content: deps.Content,
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/dead-code/investigate", handler.handleDeadCodeInvestigation)
	return nil
}
