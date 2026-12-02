// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read investigation surface (v0.8.0): the structure-inventory and
// topic-investigation mounts over internal/query/codequery, one route
// each, with no SQL, auth, or telemetry of their own.
type (
	// CodeInvestigationDeps carries the narrow dependency surface the POST
	// /api/v0/code/structure/inventory and POST
	// /api/v0/code/topics/investigate routes need.
	CodeInvestigationDeps = codequery.CodeInvestigationDeps
)

// MountCodeStructureInventory registers ONLY the POST
// /api/v0/code/structure/inventory route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeStructureInventory(mux *http.ServeMux, deps CodeInvestigationDeps) error {
	return codequery.MountCodeStructureInventory(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeTopicInvestigation registers ONLY the POST
// /api/v0/code/topics/investigate route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeTopicInvestigation(mux *http.ServeMux, deps CodeInvestigationDeps) error {
	return codequery.MountCodeTopicInvestigation(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
