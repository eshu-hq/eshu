// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/language"
)

// Code-read language-query surface (v0.8.0): the language-query mount over
// internal/query/language, with no SQL, auth, or telemetry of its own. It
// lives outside codequery on purpose: the language package already imports
// codequery, so hosting this mount there would import-cycle.
type (
	// LanguageQueryDeps carries the narrow dependency surface the POST
	// /api/v0/code/language-query route needs: the graph and content
	// backends, the query profile, and the optional operator logger and
	// metadata-rows instruments.
	LanguageQueryDeps = language.LanguageQueryDeps
)

// MountLanguageQuery registers ONLY the POST
// /api/v0/code/language-query route on mux through core's existing handler
// built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountLanguageQuery(mux *http.ServeMux, deps LanguageQueryDeps) error {
	return language.MountLanguageQuery(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
