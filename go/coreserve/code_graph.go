// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read graph surface (v0.8.0): the call-chain, compare, metrics, and
// route-callers mounts over internal/query/codequery, one route each, with
// no SQL, auth, or telemetry of their own.
type (
	// CodeGraphDeps carries the narrow dependency surface the POST
	// /api/v0/code/call-chain, POST /api/v0/code/call-chain/compare, POST
	// /api/v0/code/call-graph/metrics, and POST
	// /api/v0/code/routes/callers routes need.
	CodeGraphDeps = codequery.CodeGraphDeps
)

// MountCodeCallChain registers ONLY the POST /api/v0/code/call-chain route
// on mux through core's existing handler built from deps. It adds no SQL,
// auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeCallChain(mux *http.ServeMux, deps CodeGraphDeps) error {
	return codequery.MountCodeCallChain(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeCallChainCompare registers ONLY the POST
// /api/v0/code/call-chain/compare route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeCallChainCompare(mux *http.ServeMux, deps CodeGraphDeps) error {
	return codequery.MountCodeCallChainCompare(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeCallGraphMetrics registers ONLY the POST
// /api/v0/code/call-graph/metrics route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeCallGraphMetrics(mux *http.ServeMux, deps CodeGraphDeps) error {
	return codequery.MountCodeCallGraphMetrics(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeRouteCallers registers ONLY the POST
// /api/v0/code/routes/callers route on mux through core's existing handler
// built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeRouteCallers(mux *http.ServeMux, deps CodeGraphDeps) error {
	return codequery.MountCodeRouteCallers(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
