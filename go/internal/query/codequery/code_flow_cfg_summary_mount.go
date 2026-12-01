// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeFlowCfgSummaryDeps carries the narrow dependency surface the
// POST /api/v0/code/flow/cfg-summary route needs: the bounded code-flow
// read port plus the graph, content, and profile context the shared
// CodeHandler threads through it. A nil CodeFlow keeps the staying
// fail-closed 503 from handleCodeFlow.
type CodeFlowCfgSummaryDeps struct {
	CodeFlow CodeFlowStore
	Neo4j    GraphQuery
	Content  ContentStore
	Profile  QueryProfile
}

// MountCodeFlowCfgSummary registers ONLY the
// POST /api/v0/code/flow/cfg-summary route on mux through the existing
// handleCFGSummary handler built from deps. It is the upstream seam for
// the cfg-summary compute extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeFlowCfgSummary(mux *http.ServeMux, deps CodeFlowCfgSummaryDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeFlowCfgSummary requires a non-nil mux")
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
	mux.HandleFunc("POST /api/v0/code/flow/cfg-summary", handler.handleCFGSummary)
	return nil
}
