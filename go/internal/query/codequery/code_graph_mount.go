// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeGraphDeps carries the narrow dependency surface the four G-a code
// graph route mounts need: the graph backend selector plus the graph,
// content, and profile context the shared CodeHandler threads through them.
// The field order and types follow the CodeHandler's own order for these four fields
// (GraphBackend, Neo4j, Content, Profile), skipping CodeFlow, which none of
// the four routes reads. The shape is a uniform superset:
// the backend selector is read only by call-chain and compare, and Content
// is read only by call-chain, compare, and metrics — both fields are inert
// (forwarded unread) on route-callers, and the selector is inert on metrics
// too. A zero GraphBackend is not an error: CodeHandler.graphBackend
// resolves "" to GraphBackendNeo4j, so a zero backend selects the Neo4j lane
// and only an explicit NornicDB value renders NornicDB text. Nil-reader
// behavior is the staying handler behavior, per route: a nil Neo4j is a
// fail-closed 503 for metrics and route-callers and a graph-read failure for
// compare, but call-chain has no nil-graph guard of its own, so a nil Neo4j
// there behaves exactly as it does through the direct CodeHandler mount (no
// fail-closed refusal is added or claimed); a nil Content keeps the selector
// fail-closed for alias bodies.
type CodeGraphDeps struct {
	GraphBackend GraphBackend
	Neo4j        GraphQuery
	Content      ContentStore
	Profile      QueryProfile
}

// graphMountHandler builds the shared CodeHandler for one graph seam,
// defaulting an empty Profile to production. Any other value passes through
// to the handler's own profile normalization unchanged.
func graphMountHandler(deps CodeGraphDeps) *CodeHandler {
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	return &CodeHandler{
		GraphBackend: deps.GraphBackend,
		Neo4j:        deps.Neo4j,
		Content:      deps.Content,
		Profile:      profile,
	}
}

// MountCodeCallChain registers ONLY the POST /api/v0/code/call-chain route
// on mux through the existing handleCallChain handler built from deps. It is
// the upstream seam for the eshu-hq/eshu-api#372 extraction: callers mount
// one route without inheriting the rest of the CodeHandler surface
// (Refs eshu#9669). An empty Profile defaults to production; any other value
// passes through to the handler's own profile normalization unchanged. A nil
// mux registers nothing and returns an error.
func MountCodeCallChain(mux *http.ServeMux, deps CodeGraphDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeCallChain requires a non-nil mux")
	}
	mux.HandleFunc("POST /api/v0/code/call-chain", graphMountHandler(deps).handleCallChain)
	return nil
}

// MountCodeCallChainCompare registers ONLY the POST
// /api/v0/code/call-chain/compare route on mux through the existing
// handleCompareCodePaths handler built from deps. It is the upstream seam
// for the eshu-hq/eshu-api#373 extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface (Refs eshu#9669). An empty
// Profile defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers nothing
// and returns an error.
func MountCodeCallChainCompare(mux *http.ServeMux, deps CodeGraphDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeCallChainCompare requires a non-nil mux")
	}
	mux.HandleFunc("POST /api/v0/code/call-chain/compare", graphMountHandler(deps).handleCompareCodePaths)
	return nil
}

// MountCodeCallGraphMetrics registers ONLY the POST
// /api/v0/code/call-graph/metrics route on mux through the existing
// handleCallGraphMetrics handler built from deps. It is the upstream seam
// for the eshu-hq/eshu-api#374 extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface (Refs eshu#9669). An empty
// Profile defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers nothing
// and returns an error.
func MountCodeCallGraphMetrics(mux *http.ServeMux, deps CodeGraphDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeCallGraphMetrics requires a non-nil mux")
	}
	mux.HandleFunc("POST /api/v0/code/call-graph/metrics", graphMountHandler(deps).handleCallGraphMetrics)
	return nil
}

// MountCodeRouteCallers registers ONLY the POST
// /api/v0/code/routes/callers route on mux through the existing
// handleRouteToCaller handler built from deps. It is the upstream seam for
// the eshu-hq/eshu-api#392 extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface (Refs eshu#9669). An empty
// Profile defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers nothing
// and returns an error.
func MountCodeRouteCallers(mux *http.ServeMux, deps CodeGraphDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeRouteCallers requires a non-nil mux")
	}
	mux.HandleFunc("POST /api/v0/code/routes/callers", graphMountHandler(deps).handleRouteToCaller)
	return nil
}
