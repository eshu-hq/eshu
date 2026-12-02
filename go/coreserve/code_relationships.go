// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/entity/content/fallback"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Code-read relationships surface (v0.8.0): the relationships and
// relationship-story mounts over internal/query/codequery, one route each,
// with no SQL, auth, or telemetry of their own, plus the content
// relationship builder the code relationships route reads through.
type (
	// CodeRelationshipsDeps carries the narrow dependency surface the POST
	// /api/v0/code/relationships and POST
	// /api/v0/code/relationships/story routes need.
	CodeRelationshipsDeps = codequery.CodeRelationshipsDeps
)

// MountCodeRelationships registers ONLY the POST
// /api/v0/code/relationships route on mux through core's existing handler
// built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeRelationships(mux *http.ServeMux, deps CodeRelationshipsDeps) error {
	return codequery.MountCodeRelationships(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeRelationshipStory registers ONLY the POST
// /api/v0/code/relationships/story route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing.
func MountCodeRelationshipStory(mux *http.ServeMux, deps CodeRelationshipsDeps) error {
	return codequery.MountCodeRelationshipStory(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewCodeContentRelationshipBuilder returns the production
// querycontract.ContentRelationshipBuilder the code relationships route
// reads through: core's fallback builder, which owns the per-language and
// per-manifest-kind extraction over the narrow
// querycontract.ContentRelationshipReader port. The value is always
// present; a satellite host never substitutes its own.
func NewCodeContentRelationshipBuilder() querycontract.ContentRelationshipBuilder {
	return fallback.Builder{}
}
