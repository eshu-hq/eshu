// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"sort"
	"strings"
)

// Facet names one missing piece of the list-pagination contract. The same
// vocabulary is used by the MCP conformance package (internal/mcp/conformance)
// so a route and the tool that serves it are measured by one rule.
const (
	facetLimitParamAbsent        = "limit_param_absent"
	facetLimitNotInteger         = "limit_not_integer"
	facetLimitMinimumAbsent      = "limit_minimum_absent"
	facetLimitMinimumZero        = "limit_minimum_zero"
	facetLimitMaximumAbsent      = "limit_maximum_absent"
	facetLimitMaximumNonPositive = "limit_maximum_nonpositive"
	facetContinuationAbsent      = "continuation_absent"
	facetResponsePagination      = "response_pagination_absent"
	facetNestedArrayUnproven     = "nested_array_bound_unproven"
)

// defaultLimitName is the page-size input every list surface uses unless a
// per-surface alias in testdata/limit_aliases.json names another one.
const defaultLimitName = "limit"

// continuationNames are the exact continuation input names; any input with
// the after_ prefix (a keyset cursor) also counts, and so does the one input a
// route names in testdata/continuation_aliases.json.
var continuationNames = []string{"cursor", "offset", "rank_cursor"}

// limitFacets measures the page-size input: it must be an integer with
// minimum >= 1 and maximum > 0. It returns nil when the input conforms.
func limitFacets(inputs map[string]map[string]any, limitName string) []string {
	schema, ok := inputs[limitName]
	if !ok {
		return []string{facetLimitParamAbsent}
	}
	var out []string
	if schema["type"] != "integer" {
		out = append(out, facetLimitNotInteger)
	}
	if minimum, ok := number(schema["minimum"]); !ok {
		out = append(out, facetLimitMinimumAbsent)
	} else if minimum < 1 {
		out = append(out, facetLimitMinimumZero)
	}
	if maximum, ok := number(schema["maximum"]); !ok {
		out = append(out, facetLimitMaximumAbsent)
	} else if maximum <= 0 {
		out = append(out, facetLimitMaximumNonPositive)
	}
	return out
}

// continuationInput returns the first continuation input name, or "". alias
// is the per-route continuation input from testdata/continuation_aliases.json
// ("" when the route has none); it counts only for that route.
func continuationInput(inputs map[string]map[string]any, alias string) string {
	for _, name := range continuationNames {
		if _, ok := inputs[name]; ok {
			return name
		}
	}
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		if strings.HasPrefix(name, "after_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) > 0 {
		return names[0]
	}
	if _, ok := inputs[alias]; ok && alias != "" {
		return alias
	}
	return ""
}

// isCanonicalContinuation reports whether name already counts as a
// continuation input without an alias.
func isCanonicalContinuation(name string) bool {
	for _, canonical := range continuationNames {
		if name == canonical {
			return true
		}
	}
	return strings.HasPrefix(name, "after_")
}

// number reads a JSON number decoded as float64.
func number(raw any) (float64, bool) {
	v, ok := raw.(float64)
	return v, ok
}
