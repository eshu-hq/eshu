// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// MountCodeFlowTaintPath registers ONLY the
// POST /api/v0/code/flow/taint-path route on mux through the existing
// handleTaintPath handler built from deps. It is the upstream seam for
// the taint-path compute extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeFlowTaintPath(mux *http.ServeMux, deps CodeFlowDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeFlowTaintPath requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		CodeFlow: deps.CodeFlow,
		Neo4j:    deps.Neo4j,
		Content:  deps.Content,
		Profile:  profile,
	}
	mux.HandleFunc("POST /api/v0/code/flow/taint-path", handler.handleTaintPath)
	return nil
}
