// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package language

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// LanguageQueryDeps carries the narrow dependency surface the
// POST /api/v0/code/language-query route needs: exactly the Handler fields
// the route reads -- the graph and content backends, the query profile, and
// the optional operator logger and metadata-rows instruments. A nil Neo4j
// keeps the staying graphless fallbacks from queryByLanguageWithSemanticFilter
// (content-index fallback or the graph-only-entity 501); a nil Content keeps
// the staying unenriched answers; nil Logger and nil Instruments keep the
// staying skip-logging and span-attributes-only behavior.
type LanguageQueryDeps struct {
	Neo4j       querycontract.GraphQuery
	Content     querycontract.ContentStore
	Profile     querycontract.QueryProfile
	Logger      *slog.Logger
	Instruments *telemetry.Instruments
}

// MountLanguageQuery registers ONLY the POST /api/v0/code/language-query
// route on mux through the existing handleLanguageQuery handler built from
// deps. It is the upstream seam for the eshu-api language-query extraction
// (eshu-hq/eshu-api#388, Refs eshu#9669): callers mount one route without
// inheriting any other surface, and codequery cannot host this mount itself
// (an import cycle: this package already imports codequery for the
// repository selector and language-query grant, so codequery mounting a
// language.Handler would cycle back).
//
// An empty Profile passes through to the handler's own profile normalization
// unchanged. Handler.profile (handler.go:119-124) maps it through
// querycontract.NormalizeQueryProfile to "", and the capability gate resolves
// that to production's ceiling (maxTruthLevel's default arm returns
// support.ProductionMax for any profile without its own max), so the request
// serves 200 instead of answering 501 -- while the truth envelope echoes the
// normalized (empty) profile, exactly as a direct Handler.Mount does. The
// mount deliberately does NOT default the profile itself -- unlike the
// codequery code-flow mounts, which pin an explicit production default --
// because the handler already normalizes; a mount-side default would only
// duplicate that normalization, change the echoed truth profile, and risk
// drifting from core. A nil mux registers nothing and returns an error.
func MountLanguageQuery(mux *http.ServeMux, deps LanguageQueryDeps) error {
	if mux == nil {
		return errors.New("language: MountLanguageQuery requires a non-nil mux")
	}
	handler := &Handler{
		Neo4j:       deps.Neo4j,
		Content:     deps.Content,
		Profile:     deps.Profile,
		Logger:      deps.Logger,
		Instruments: deps.Instruments,
	}
	mux.HandleFunc("POST /api/v0/code/language-query", handler.handleLanguageQuery)
	return nil
}
