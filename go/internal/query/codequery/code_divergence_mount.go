// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeDivergenceDeps carries the narrow dependency surface the three code
// divergence route mounts need: the content store the handlers type-assert
// to divergenceStore (handleDivergenceFindings in divergence.go,
// handleDivergenceInvestigate in divergence_investigate.go, and
// handleDivergenceReport in divergence_report.go all fail closed with the
// staying 503 naming errDivergenceFindingsUnavailable when Content is nil
// or lacks the port), plus the graph reader the wrapper-bypass and
// convention-outlier depth tracks read through h.Neo4j.Run
// (runWrapperGraphRows and runOutlierGraphRows in wrapper_bypass_read.go;
// a nil Neo4j degrades those tracks to counted suppressions or a
// point-lookup refusal), the graph backend selector the wrapper Cypher
// builders branch on (wrapper_bypass_cypher.go via h.graphBackend(); a zero
// GraphBackend resolves to GraphBackendNeo4j exactly as on the direct
// mount), and the profile context the shared CodeHandler threads through
// them. A nil Content keeps the staying fail-closed 503s.
// Admission pin: CodeDivergenceReadAdmission (code_divergence_read_admission.go)
// re-declares exactly the six reads this surface admits:
// DivergenceGroupStats, DivergenceMembers, DivergenceMembersByEntityID,
// DriftedFindingStats, DriftedFindingRows, plus the bounded graph
// traversal Run. Upstream seams for eshu-hq/eshu-api#380 (findings), #381
// (investigate), #382 (report). Refs eshu#9669.
type CodeDivergenceDeps struct {
	GraphBackend GraphBackend
	Content      ContentStore
	Neo4j        GraphQuery
	Profile      QueryProfile
}

// MountCodeDivergenceFindings registers ONLY the
// POST /api/v0/code/divergence/findings route on mux through the existing
// handleDivergenceFindings handler built from deps. It is the upstream seam
// for the divergence/findings extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile defaults
// to production; any other value passes through to the handler's own
// profile normalization unchanged. A nil mux registers nothing and returns
// an error.
func MountCodeDivergenceFindings(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDivergenceFindings requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		GraphBackend: deps.GraphBackend,
		Content:      deps.Content,
		Neo4j:        deps.Neo4j,
		Profile:      profile,
	}
	mux.HandleFunc("POST /api/v0/code/divergence/findings", handler.handleDivergenceFindings)
	return nil
}

// MountCodeDivergenceInvestigate registers ONLY the
// POST /api/v0/code/divergence/investigate route on mux through the
// existing handleDivergenceInvestigate handler built from deps. It is the
// upstream seam for the divergence/investigate extraction: callers mount
// one route without inheriting the rest of the CodeHandler surface. An
// empty Profile defaults to production; any other value passes through to
// the handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeDivergenceInvestigate(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDivergenceInvestigate requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		GraphBackend: deps.GraphBackend,
		Content:      deps.Content,
		Neo4j:        deps.Neo4j,
		Profile:      profile,
	}
	mux.HandleFunc("POST /api/v0/code/divergence/investigate", handler.handleDivergenceInvestigate)
	return nil
}

// MountCodeDivergenceReport registers ONLY the
// POST /api/v0/code/divergence/report route on mux through the existing
// handleDivergenceReport handler built from deps. It is the upstream seam
// for the divergence/report extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile defaults
// to production; any other value passes through to the handler's own
// profile normalization unchanged. A nil mux registers nothing and returns
// an error.
func MountCodeDivergenceReport(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeDivergenceReport requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		GraphBackend: deps.GraphBackend,
		Content:      deps.Content,
		Neo4j:        deps.Neo4j,
		Profile:      profile,
	}
	mux.HandleFunc("POST /api/v0/code/divergence/report", handler.handleDivergenceReport)
	return nil
}
