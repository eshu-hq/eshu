// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// CodeRelationshipsDeps carries the narrow dependency surface the two code
// relationship route mounts need: the bounded graph and content read ports
// plus the profile context the shared CodeHandler threads through them, and
// the content-relationship builder the relationships fallback consumes.
//
// The relationships route REQUIRES ContentRelationships: a nil builder keeps
// the staying fail-closed 503 (errContentRelationshipBuilderNotConfigured on
// the content-fallback path), so the seam forwards it unchanged. The story
// route never reads ContentRelationships on its graph path — with Neo4j
// wired a nil builder still serves 200 there; only the no-graph fallback
// inside the story reads reaches the builder, exactly as on the direct
// mount.
//
// Admission pin: both routes admit their reads through the
// CodeRelationshipReadAdmission pin (17 methods; the builder sits outside the
// pin). This is the upstream seam for the eshu-hq/eshu-api#390 (relationships)
// and eshu-hq/eshu-api#391 (story) extractions (Refs eshu#9669): callers mount
// one route without inheriting the rest of the CodeHandler surface.
type CodeRelationshipsDeps struct {
	GraphBackend GraphBackend
	Neo4j        GraphQuery
	Content      ContentStore
	Profile      QueryProfile
	// ContentRelationships builds an entity's content-derived relationships
	// for the POST /api/v0/code/relationships content fallback. Required by
	// MountCodeRelationships (nil keeps the staying 503); unread on the
	// MountCodeRelationshipStory graph path (see the type godoc).
	ContentRelationships querycontract.ContentRelationshipBuilder
}

// MountCodeRelationships registers ONLY the
// POST /api/v0/code/relationships route on mux through the existing
// handleRelationships handler built from deps. It is the upstream seam for
// the relationships extraction (eshu-hq/eshu-api#390, Refs eshu#9669):
// callers mount one route without inheriting the rest of the CodeHandler
// surface. An empty Profile defaults to production; any other value passes
// through to the handler's own profile normalization unchanged. A nil mux
// registers nothing and returns an error.
func MountCodeRelationships(mux *http.ServeMux, deps CodeRelationshipsDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeRelationships requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		GraphBackend:         deps.GraphBackend,
		Neo4j:                deps.Neo4j,
		Content:              deps.Content,
		Profile:              profile,
		ContentRelationships: deps.ContentRelationships,
	}
	mux.HandleFunc("POST /api/v0/code/relationships", handler.handleRelationships)
	return nil
}

// MountCodeRelationshipStory registers ONLY the
// POST /api/v0/code/relationships/story route on mux through the existing
// handleRelationshipStory handler built from deps. It is the upstream seam
// for the relationship-story extraction (eshu-hq/eshu-api#391, Refs
// eshu#9669): callers mount one route without inheriting the rest of the
// CodeHandler surface. An empty Profile defaults to production; any other
// value passes through to the handler's own profile normalization unchanged.
// A nil mux registers nothing and returns an error. ContentRelationships is
// accepted for a shared Deps shape and forwarded unchanged; the story reads
// it only on its no-graph fallback, exactly as the direct mount does.
func MountCodeRelationshipStory(mux *http.ServeMux, deps CodeRelationshipsDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeRelationshipStory requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		GraphBackend:         deps.GraphBackend,
		Neo4j:                deps.Neo4j,
		Content:              deps.Content,
		Profile:              profile,
		ContentRelationships: deps.ContentRelationships,
	}
	mux.HandleFunc("POST /api/v0/code/relationships/story", handler.handleRelationshipStory)
	return nil
}
