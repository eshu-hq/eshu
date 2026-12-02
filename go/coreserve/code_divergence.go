// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read divergence surface (v0.8.0): the divergence mounts over
// internal/query/codequery, one route each, with no SQL, auth, or
// telemetry of their own.
type (
	// CodeDivergenceDeps carries the narrow dependency surface the POST
	// /api/v0/code/divergence/findings, POST
	// /api/v0/code/divergence/investigate, and POST
	// /api/v0/code/divergence/report routes need.
	CodeDivergenceDeps = codequery.CodeDivergenceDeps
)

// MountCodeDivergenceFindings registers ONLY the POST
// /api/v0/code/divergence/findings route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDivergenceFindings(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	return codequery.MountCodeDivergenceFindings(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeDivergenceInvestigate registers ONLY the POST
// /api/v0/code/divergence/investigate route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDivergenceInvestigate(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	return codequery.MountCodeDivergenceInvestigate(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeDivergenceReport registers ONLY the POST
// /api/v0/code/divergence/report route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeDivergenceReport(mux *http.ServeMux, deps CodeDivergenceDeps) error {
	return codequery.MountCodeDivergenceReport(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
