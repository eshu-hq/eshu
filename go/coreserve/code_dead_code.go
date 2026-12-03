// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read dead-code surface (v0.8.0): the dead-code mounts over
// internal/query/codequery, one route each, with no SQL, auth, or
// telemetry of their own.
type (
	// CodeDeadCodeDeps carries the narrow dependency surface the POST
	// /api/v0/code/dead-code, POST /api/v0/code/dead-code/cross-repo, and
	// POST /api/v0/code/dead-code/investigate routes need.
	CodeDeadCodeDeps = codequery.CodeDeadCodeDeps
)

// MountCodeDeadCode registers ONLY the POST /api/v0/code/dead-code route
// on mux through core's existing handler built from deps. It adds no SQL,
// auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDeadCode(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	return codequery.MountCodeDeadCode(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeDeadCodeCrossRepo registers ONLY the POST
// /api/v0/code/dead-code/cross-repo route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDeadCodeCrossRepo(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	return codequery.MountCodeDeadCodeCrossRepo(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeDeadCodeInvestigate registers ONLY the POST
// /api/v0/code/dead-code/investigate route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDeadCodeInvestigate(mux *http.ServeMux, deps CodeDeadCodeDeps) error {
	return codequery.MountCodeDeadCodeInvestigate(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
