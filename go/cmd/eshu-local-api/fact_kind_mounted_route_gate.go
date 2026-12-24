// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// factKindReadSurfaceNone is the literal sentinel
// specs/fact-kind-registry.v1.yaml uses for a family with no read surface.
const factKindReadSurfaceNone = "none"

// factKindRegistryFamiliesFile is the minimal shape read from
// specs/fact-kind-registry.v1.yaml: only the family-level read_surface field.
type factKindRegistryFamiliesFile struct {
	Families map[string]struct {
		ReadSurface string `yaml:"read_surface"`
	} `yaml:"families"`
}

// loadFactKindRegistryReadSurfaces reads the family-level read_surface field
// from specs/fact-kind-registry.v1.yaml, keyed by family name. Families with
// no read_surface or the "none" sentinel are omitted. A missing or malformed
// file is an error: a silent empty read would falsely report every family as
// covered. This loader lived in internal/mcp until that package retired to
// the eshu-mcp satellite (#13258); this gate is its remaining consumer.
func loadFactKindRegistryReadSurfaces(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is the committed fact-kind registry under specs/, resolved by the test from its own file location
	if err != nil {
		return nil, fmt.Errorf("read fact-kind registry %s: %w", path, err)
	}
	var parsed factKindRegistryFamiliesFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse fact-kind registry %s: %w", path, err)
	}
	if len(parsed.Families) == 0 {
		return nil, fmt.Errorf("fact-kind registry %s: no families found", path)
	}
	out := make(map[string]string, len(parsed.Families))
	for family, entry := range parsed.Families {
		surface := strings.TrimSpace(entry.ReadSurface)
		if surface == "" || surface == factKindReadSurfaceNone {
			continue
		}
		out[family] = surface
	}
	return out, nil
}

// splitAPIRouteSurface splits a "METHOD /path" surface name into an uppercase
// HTTP method and slash-separated path segments with the trailing slash
// stripped, for positional route-template matching.
func splitAPIRouteSurface(surface string) (method string, segments []string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(surface), " ", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", nil, false
	}
	method = strings.ToUpper(parts[0])
	path := strings.TrimSuffix(parts[1], "/")
	segments = strings.Split(strings.Trim(path, "/"), "/")
	return method, segments, true
}

// isRoutePathParamSegment reports whether segment is a "{param}"-style
// template placeholder.
func isRoutePathParamSegment(segment string) bool {
	return strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") && len(segment) > 2
}

// routePathParamPlaceholder is the literal path segment substituted for every
// "{param}"-style template segment when a fact-kind-registry read_surface
// literal is turned into a synthetic request path. Its value is irrelevant --
// *http.ServeMux matches any non-empty segment against a wildcard -- only
// non-emptiness matters.
const routePathParamPlaceholder = "x"

// syntheticRequestForRouteSurface builds a synthetic, unsent *http.Request
// for a "METHOD /path" read_surface literal (for example
// "GET /api/v0/incidents/{incident_id}/context"), substituting
// routePathParamPlaceholder for every "{param}" segment so the request has a
// concrete path *http.ServeMux can match against a registered wildcard
// pattern.
func syntheticRequestForRouteSurface(surface string) (*http.Request, error) {
	method, segments, ok := splitAPIRouteSurface(surface)
	if !ok {
		return nil, fmt.Errorf("read_surface %q is not a well-formed \"METHOD /path\" literal", surface)
	}
	concrete := make([]string, len(segments))
	for i, seg := range segments {
		if isRoutePathParamSegment(seg) {
			concrete[i] = routePathParamPlaceholder
			continue
		}
		concrete[i] = seg
	}
	path := "/" + strings.Join(concrete, "/")
	return httptest.NewRequest(method, path, nil), nil
}

// factKindReadSurfaceMounted reports whether a fact-kind-registry
// read_surface literal resolves to a route actually registered on mux --
// not merely documented in the OpenAPI-derived surface inventory
// (capabilitycatalog.LoadSurfaceInventory), the two being
// capable of drifting apart: a route can be declared in an
// internal/query/openapi/paths/<family>/ fragment (and so appear in the
// served OpenAPI spec)
// without its handler's Mount ever being called by the production wiring
// that builds mux, in which case a caller following the documented route
// gets a live 404.
//
// mux.Handler(req) is the stdlib's own route-resolution entrypoint: for a
// request matching a registered pattern it returns that exact pattern
// string; for anything else (including a syntactically valid but
// unregistered path) it returns the empty string alongside the internal
// NotFoundHandler. An empty returned pattern is therefore conclusive
// evidence the route is not mounted on mux, regardless of what any
// documentation claims.
func factKindReadSurfaceMounted(mux *http.ServeMux, surface string) (mounted bool, matchedPattern string, err error) {
	req, err := syntheticRequestForRouteSurface(surface)
	if err != nil {
		return false, "", err
	}
	_, pattern := mux.Handler(req)
	return pattern != "", pattern, nil
}
