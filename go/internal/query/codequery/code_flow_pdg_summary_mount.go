// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeFlowDeps is the single family dependency surface for the three
// remaining code-flow route mounts (pdg-summary, reaching-def, taint-path).
// It aliases the pilot CodeFlowCfgSummaryDeps shape: the bounded code-flow
// read port plus the graph, content, and profile context the shared
// CodeHandler threads through it. A nil CodeFlow keeps the staying
// fail-closed 503 from handleCodeFlow. The alias keeps one Deps name per
// frozen pin family (D1) without renaming or removing the pilot names.
type CodeFlowDeps = CodeFlowCfgSummaryDeps

// MountCodeFlowPdgSummary registers ONLY the
// POST /api/v0/code/flow/pdg-summary route on mux through the existing
// handlePDGSummary handler built from deps. It is the upstream seam for
// the pdg-summary compute extraction: callers mount one route without
// inheriting the rest of the CodeHandler surface. An empty Profile
// defaults to production; any other value passes through to the
// handler's own profile normalization unchanged. A nil mux registers
// nothing and returns an error.
func MountCodeFlowPdgSummary(mux *http.ServeMux, deps CodeFlowDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeFlowPdgSummary requires a non-nil mux")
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
	mux.HandleFunc("POST /api/v0/code/flow/pdg-summary", handler.handlePDGSummary)
	return nil
}
