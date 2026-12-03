// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read cypher surface (v0.8.0): the read-only Cypher gate mounts over
// internal/query/codequery, one route each, with no SQL, auth, or
// telemetry of their own. No Cypher is written here: the mutation-keyword
// rejection, LIMIT injection, timeout, and row cap live in core's
// handlers, which these mounts forward to unchanged.
type (
	// CodeCypherDeps carries the narrow dependency surface the POST
	// /api/v0/code/cypher and POST /api/v0/code/visualize routes need:
	// the bounded graph read port plus the profile context the shared
	// handler threads through them.
	CodeCypherDeps = codequery.CodeCypherDeps
)

// MountCodeCypher registers ONLY the POST /api/v0/code/cypher route on mux
// through core's existing handler built from deps. It adds no SQL, auth,
// or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeCypher(mux *http.ServeMux, deps CodeCypherDeps) error {
	return codequery.MountCodeCypher(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeVisualize registers ONLY the POST /api/v0/code/visualize route
// on mux through core's existing handler built from deps. It adds no SQL,
// auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeVisualize(mux *http.ServeMux, deps CodeCypherDeps) error {
	return codequery.MountCodeVisualize(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
