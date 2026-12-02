// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeInvestigationDeps carries the narrow dependency surface the
// POST /api/v0/code/structure/inventory and
// POST /api/v0/code/topics/investigate routes need: the bounded content
// read port plus the graph and profile context the shared CodeHandler
// threads through them. A nil Content keeps the staying fail-closed 503s:
// structuralInventoryData answers errStructuralInventoryUnavailable and
// codeTopicRows answers ErrCodeTopicBackendUnavailable.
type CodeInvestigationDeps struct {
	Content ContentStore
	Neo4j   GraphQuery
	Profile QueryProfile
}

// MountCodeStructureInventory registers ONLY the
// POST /api/v0/code/structure/inventory route on mux through the existing
// handleStructuralInventory handler built from deps. It is the upstream
// seam for the structure/inventory extraction: callers mount one route
// without inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the handler's
// own profile normalization unchanged. A nil mux registers nothing and
// returns an error.
func MountCodeStructureInventory(mux *http.ServeMux, deps CodeInvestigationDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeStructureInventory requires a non-nil mux")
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
	mux.HandleFunc("POST /api/v0/code/structure/inventory", handler.handleStructuralInventory)
	return nil
}

// MountCodeTopicInvestigation registers ONLY the
// POST /api/v0/code/topics/investigate route on mux through the existing
// handleTopicInvestigation handler built from deps. It is the upstream seam
// for the topics/investigate extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile defaults
// to production; any other value passes through to the handler's own
// profile normalization unchanged. A nil mux registers nothing and returns
// an error.
func MountCodeTopicInvestigation(mux *http.ServeMux, deps CodeInvestigationDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeTopicInvestigation requires a non-nil mux")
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
	mux.HandleFunc("POST /api/v0/code/topics/investigate", handler.handleTopicInvestigation)
	return nil
}
