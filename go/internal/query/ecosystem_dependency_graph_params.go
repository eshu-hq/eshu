// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// ecosystemDependencyGraphParams is the validated request shape.
type ecosystemDependencyGraphParams struct {
	scope            string
	matchPatterns    []string
	includeSummaries bool
	includeEdges     bool
	limit            int
	cursor           ecosystemDependencyGraphCursor
	hasCursor        bool
	repoFilter       ecosystemRepoFilter
	edgeFilter       ecosystemEdgeFilter
}

// parseEcosystemDependencyGraphParams validates scope, match,
// include_summaries, include_edges, include_stubs, org, verbs,
// exclude_tools, limit, and cursor fail-closed: any value outside the
// documented set is a 400 before any backend read.
func parseEcosystemDependencyGraphParams(r *http.Request) (ecosystemDependencyGraphParams, error) {
	query := r.URL.Query()
	params := ecosystemDependencyGraphParams{
		scope: ecosystemScopeConnected, includeSummaries: true, includeEdges: true,
		limit: ecosystemDependencyGraphDefaultLimit,
	}
	if raw := strings.TrimSpace(query.Get("scope")); raw != "" {
		params.scope = raw
	}
	switch params.scope {
	case ecosystemScopePlatform, ecosystemScopeConnected, ecosystemScopeAll:
	default:
		return ecosystemDependencyGraphParams{}, fmt.Errorf("unsupported scope %q", params.scope)
	}
	var err error
	if params.includeSummaries, err = parseEcosystemBool(query.Get("include_summaries"), "include_summaries", true); err != nil {
		return ecosystemDependencyGraphParams{}, err
	}
	if params.includeEdges, err = parseEcosystemBool(query.Get("include_edges"), "include_edges", true); err != nil {
		return ecosystemDependencyGraphParams{}, err
	}
	if params.repoFilter, err = parseEcosystemRepoFilter(query.Get("org"), query.Get("include_stubs")); err != nil {
		return ecosystemDependencyGraphParams{}, err
	}
	if params.edgeFilter, err = parseEcosystemEdgeFilter(query.Get("verbs"), query.Get("exclude_tools")); err != nil {
		return ecosystemDependencyGraphParams{}, err
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 || limit > ecosystemDependencyGraphMaxLimit {
			return ecosystemDependencyGraphParams{}, fmt.Errorf(
				"limit must be a positive integer at most %d", ecosystemDependencyGraphMaxLimit)
		}
		params.limit = limit
	}
	if raw := query.Get("cursor"); raw != "" {
		cursor, err := decodeEcosystemDependencyGraphCursor(raw)
		if err != nil {
			return ecosystemDependencyGraphParams{}, err
		}
		params.cursor = cursor
		params.hasCursor = true
	}
	if raw := query.Get("match"); raw != "" {
		parts := strings.Split(raw, ",")
		if len(parts) > ecosystemDependencyGraphMaxMatchPatterns {
			return ecosystemDependencyGraphParams{}, fmt.Errorf("match supports at most %d patterns", ecosystemDependencyGraphMaxMatchPatterns)
		}
		for _, part := range parts {
			pattern := strings.TrimSpace(part)
			if pattern == "" {
				return ecosystemDependencyGraphParams{}, fmt.Errorf("match patterns must not be empty")
			}
			if _, err := path.Match(pattern, ""); err != nil {
				return ecosystemDependencyGraphParams{}, fmt.Errorf("invalid match pattern %q", pattern)
			}
			params.matchPatterns = append(params.matchPatterns, pattern)
		}
	}
	return params, nil
}

// parseEcosystemBool reads one strict boolean query parameter: absent keeps
// the default, anything but "true" or "false" is a 400.
func parseEcosystemBool(raw, name string, fallback bool) (bool, error) {
	switch raw {
	case "":
		return fallback, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false", name)
}
