// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read search surface (v0.8.0): the search and symbol-search mounts
// over internal/query/codequery, one route each, with no SQL, auth, or
// telemetry of their own.
type (
	// CodeSearchDeps carries the narrow dependency surface the POST
	// /api/v0/code/search and POST /api/v0/code/symbols/search routes
	// need: the graph and content readers plus the profile context the
	// shared handler threads through them, and the hybrid ranker the
	// search route consults (nil serves the lexical content order
	// unchanged, exactly as core does when the ranker is unset).
	CodeSearchDeps = codequery.CodeSearchDeps
)

// MountCodeSearch registers ONLY the POST /api/v0/code/search route on mux
// through core's existing handler built from deps. It adds no SQL, auth,
// or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeSearch(mux *http.ServeMux, deps CodeSearchDeps) error {
	return codequery.MountCodeSearch(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeSymbolSearch registers ONLY the POST
// /api/v0/code/symbols/search route on mux through core's existing handler
// built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeSymbolSearch(mux *http.ServeMux, deps CodeSearchDeps) error {
	return codequery.MountCodeSymbolSearch(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
