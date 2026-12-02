// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeCypherDeps carries the narrow dependency surface the POST
// /api/v0/code/cypher and POST /api/v0/code/visualize route mounts need:
// the bounded graph read port plus the profile context the shared
// CodeHandler threads through them. Both handlers read exactly these two
// CodeHandler fields and nothing else: handleCypherQuery reads Profile via
// h.profile and Neo4j via h.Neo4j.Run, and handleVisualizeQuery reads the
// same two (Profile via h.profile and h.visualizationGraphQueryTruth, Neo4j
// via h.Neo4j.Run); neither handler touches GraphBackend, Content, or any
// other CodeHandler field, so the mount forwards nothing else. The mount
// adds no validation of its own: the read-only Cypher gate (mutation
// keyword rejection, LIMIT injection, timeout, row cap) lives in the
// handlers, and the admitted graph read stays the one the
// CodeCypherReadAdmission pin re-declares: the handlers call Run only
// (the GraphQuery port also carries RunSingle, which neither handler
// calls).
//
// Upstream seam for the cypher/visualize extraction (eshu-hq/eshu-api#376
// and #398, Refs eshu#9669): callers mount one route without inheriting the
// rest of the CodeHandler surface.
type CodeCypherDeps struct {
	Neo4j   GraphQuery
	Profile QueryProfile
}

// MountCodeCypher registers ONLY the POST /api/v0/code/cypher route on mux
// through the existing handleCypherQuery handler built from deps. It is the
// upstream seam for the cypher extraction (eshu-hq/eshu-api#376, Refs
// eshu#9669): callers mount one route without inheriting the rest of the
// CodeHandler surface. An empty Profile defaults to production; any other
// value passes through to the handler's own profile normalization
// unchanged. A nil mux registers nothing and returns an error.
func MountCodeCypher(mux *http.ServeMux, deps CodeCypherDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeCypher requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/cypher", handler.handleCypherQuery)
	return nil
}

// MountCodeVisualize registers ONLY the POST /api/v0/code/visualize route
// on mux through the existing handleVisualizeQuery handler built from deps.
// It is the upstream seam for the visualize extraction
// (eshu-hq/eshu-api#398, Refs eshu#9669): callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile defaults
// to production; any other value passes through to the handler's own
// profile normalization unchanged. A nil mux registers nothing and returns
// an error.
func MountCodeVisualize(mux *http.ServeMux, deps CodeCypherDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeVisualize requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/visualize", handler.handleVisualizeQuery)
	return nil
}
