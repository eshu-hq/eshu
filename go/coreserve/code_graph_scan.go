// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read graph-scan surface (v0.8.0): the bundles, complexity,
// quality-inspect, and imports-investigate mounts over
// internal/query/codequery, one route each, with no SQL, auth, or
// telemetry of their own.
type (
	// CodeGraphScanDeps carries the narrow dependency surface the POST
	// /api/v0/code/bundles, POST /api/v0/code/complexity, POST
	// /api/v0/code/quality/inspect, and POST
	// /api/v0/code/imports/investigate routes need.
	CodeGraphScanDeps = codequery.CodeGraphScanDeps
)

// MountCodeBundles registers ONLY the POST /api/v0/code/bundles route on
// mux through core's existing handler built from deps. It adds no SQL,
// auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeBundles(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	return codequery.MountCodeBundles(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeComplexity registers ONLY the POST /api/v0/code/complexity
// route on mux through core's existing handler built from deps. It adds no
// SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeComplexity(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	return codequery.MountCodeComplexity(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeQualityInspect registers ONLY the POST
// /api/v0/code/quality/inspect route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeQualityInspect(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	return codequery.MountCodeQualityInspect(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeImportsInvestigate registers ONLY the POST
// /api/v0/code/imports/investigate route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeImportsInvestigate(mux *http.ServeMux, deps CodeGraphScanDeps) error {
	return codequery.MountCodeImportsInvestigate(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
