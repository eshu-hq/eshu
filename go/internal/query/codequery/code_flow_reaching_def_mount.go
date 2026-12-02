// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// MountCodeFlowReachingDef registers ONLY the
// POST /api/v0/code/flow/reaching-def route on mux through the existing
// handleReachingDef handler built from deps. It is the upstream seam for
// the reaching-def compute extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeFlowReachingDef(mux *http.ServeMux, deps CodeFlowDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeFlowReachingDef requires a non-nil mux")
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
	mux.HandleFunc("POST /api/v0/code/flow/reaching-def", handler.handleReachingDef)
	return nil
}
