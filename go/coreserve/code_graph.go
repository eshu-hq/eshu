// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Code-read graph surface (v0.8.0): the call-chain, compare, metrics, and
// route-callers mounts over internal/query/codequery, one route each, with
// no SQL, auth, or telemetry of their own, plus the lazy shared graph
// handle behind them.
type (
	// CodeGraphDeps carries the narrow dependency surface the POST
	// /api/v0/code/call-chain, POST /api/v0/code/call-chain/compare, POST
	// /api/v0/code/call-graph/metrics, and POST
	// /api/v0/code/routes/callers routes need.
	CodeGraphDeps = codequery.CodeGraphDeps

	// CodeGraph is the lazy shared Bolt driver handle behind the code
	// mounts: one driver per process, opened from the upstream Neo4j env
	// (ESHU_NEO4J_*/NEO4J_*, ESHU_GRAPH_BACKEND, upstream defaults) with
	// no ESHU_API_* fork. Open validates the env without dialing;
	// Verify checks connectivity bounded by
	// ESHU_NEO4J_VERIFY_TIMEOUT; Reader builds the read-only executor
	// each mount serves through. A nil *CodeGraph is safe: Reader
	// returns a literal nil interface. The zero value is not usable
	// (Reader panics): construct with OpenCodeGraph.
	CodeGraph = query.CodeGraph
)

// OpenCodeGraph opens the lazy shared Bolt driver handle for the code
// mounts from the upstream Neo4j env through the injected getenv. It is a
// one-line forward over core's own handle: it returns an error, and no
// handle, when the env is invalid, before any dial. The database default
// derives from the backend (neo4j for the Neo4j backend, nornic
// otherwise); MaxConns reports the effective
// ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE (upstream default 100), which a
// satellite deployment must set explicitly and budget-check.
func OpenCodeGraph(ctx context.Context, getenv func(string) string, logger *slog.Logger, instruments *telemetry.Instruments) (*CodeGraph, error) {
	return query.OpenCodeGraph(ctx, getenv, logger, instruments) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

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
