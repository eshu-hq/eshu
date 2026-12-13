// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"sort"
	"strings"
)

// Facet names one missing piece of the list-pagination contract. The names
// and rules match internal/query/openapi/conformance, so a tool and the route
// it serves are measured the same way; MCP adds backing_route_not_scalar
// because tools declare no output schema.
const (
	facetLimitParamAbsent        = "limit_param_absent"
	facetLimitNotInteger         = "limit_not_integer"
	facetLimitMinimumAbsent      = "limit_minimum_absent"
	facetLimitMinimumZero        = "limit_minimum_zero"
	facetLimitMaximumAbsent      = "limit_maximum_absent"
	facetLimitMaximumNonPositive = "limit_maximum_nonpositive"
	facetContinuationAbsent      = "continuation_absent"
	facetBackingRouteNotScalar   = "backing_route_not_scalar"
)

// defaultLimitName is the page-size argument unless testdata/limit_aliases.json
// names another one for the tool.
const defaultLimitName = "limit"

// continuationNames are the exact continuation argument names; any argument
// with the after_ prefix also counts, and so does the one argument a tool
// names in testdata/continuation_aliases.json.
var continuationNames = []string{"cursor", "offset", "rank_cursor"}

// limitFacets measures the page-size argument: an integer with minimum >= 1
// and maximum > 0. It returns nil when the argument conforms.
func limitFacets(props map[string]any, limitName string) []string {
	schema, ok := props[limitName].(map[string]any)
	if !ok {
		return []string{facetLimitParamAbsent}
	}
	var out []string
	if schema["type"] != "integer" {
		out = append(out, facetLimitNotInteger)
	}
	if minimum, ok := schema["minimum"].(float64); !ok {
		out = append(out, facetLimitMinimumAbsent)
	} else if minimum < 1 {
		out = append(out, facetLimitMinimumZero)
	}
	if maximum, ok := schema["maximum"].(float64); !ok {
		out = append(out, facetLimitMaximumAbsent)
	} else if maximum <= 0 {
		out = append(out, facetLimitMaximumNonPositive)
	}
	return out
}

// continuationArg returns the first continuation argument name, or "". alias
// is the tool's continuation alias ("" when it has none); it counts only for
// that tool.
func continuationArg(props map[string]any, alias string) string {
	for _, name := range continuationNames {
		if _, ok := props[name]; ok {
			return name
		}
	}
	names := make([]string, 0, len(props))
	for name := range props {
		if strings.HasPrefix(name, "after_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) > 0 {
		return names[0]
	}
	if _, ok := props[alias]; ok && alias != "" {
		return alias
	}
	return ""
}

// isCanonicalContinuation reports whether name already counts as a
// continuation argument without an alias.
func isCanonicalContinuation(name string) bool {
	for _, canonical := range continuationNames {
		if name == canonical {
			return true
		}
	}
	return strings.HasPrefix(name, "after_")
}
