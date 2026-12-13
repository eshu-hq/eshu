// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// toolSurface is what the tool gate measures for one read-only tool.
type toolSurface struct {
	name   string
	props  map[string]any
	routes []string
}

// toolReport is the classification of every read-only tool.
type toolReport struct {
	compliant  []string
	scalar     []string
	pending    []string
	violations []string
}

func (r *toolReport) violate(format string, args ...any) {
	r.violations = append(r.violations, fmt.Sprintf(format, args...))
}

// classifyTools places every tool in exactly one bucket: compliant, scalar
// allowlist, or pending ledger. A tool is scalar only when it declares no
// limit or continuation argument, the allowlist names it, and the single
// HTTP route it calls is on the HTTP scalar allowlist.
func classifyTools(tools []toolSurface, l toolLedgers) toolReport {
	var r toolReport
	byName := map[string]toolSurface{}
	for _, tool := range tools {
		byName[tool.name] = tool
	}
	for name := range l.scalar {
		if _, ok := byName[name]; !ok {
			r.violate("%s: stale scalar allowlist row, no such read-only tool", name)
		}
		if _, both := l.pending[name]; both {
			r.violate("%s: listed in both the scalar allowlist and the pending ledger", name)
		}
	}
	for name := range l.pending {
		if _, ok := byName[name]; !ok {
			r.violate("%s: stale pending ledger row, no such read-only tool", name)
		}
	}
	for name, alias := range l.aliases {
		tool, ok := byName[name]
		switch {
		case !ok:
			r.violate("%s: stale limit alias, no such read-only tool", name)
		case tool.props[alias.Param] == nil:
			r.violate("%s: limit alias names %q, which the tool does not declare", name, alias.Param)
		case strings.TrimSpace(alias.Reason) == "":
			r.violate("%s: limit alias needs a reason", name)
		}
	}
	for name, alias := range l.continuations {
		if _, ok := byName[name]; !ok {
			r.violate("%s: stale continuation alias, no such read-only tool", name)
		} else if strings.TrimSpace(alias.Reason) == "" || alias.Param == "" {
			r.violate("%s: continuation alias needs a param and a reason", name)
		}
	}
	sorted := slices.Clone(tools)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].name < sorted[j].name })
	for _, tool := range sorted {
		classifyTool(&r, tool, l)
	}
	return r
}

func classifyTool(r *toolReport, tool toolSurface, l toolLedgers) {
	limitName := defaultLimitName
	if alias, ok := l.aliases[tool.name]; ok {
		limitName = alias.Param
	}
	contAlias := checkContinuationAlias(r, tool, limitName, l)
	var listFacets []string
	listFacets = append(listFacets, limitFacets(tool.props, limitName)...)
	if continuationArg(tool.props, contAlias) == "" {
		listFacets = append(listFacets, facetContinuationAbsent)
	}
	slices.Sort(listFacets)
	_, hasLimit := tool.props[limitName]
	declaresList := hasLimit || continuationArg(tool.props, contAlias) != ""
	backedByScalar := len(tool.routes) == 1 && l.httpScalar[tool.routes[0]]

	entry, isScalar := l.scalar[tool.name]
	recorded, isPending := l.pending[tool.name]
	switch {
	case isScalar:
		checkScalarTool(r, tool, entry, declaresList, l)
		r.scalar = append(r.scalar, tool.name)
	case isPending:
		checkPendingTool(r, tool.name, recorded, expectedToolPending(declaresList, listFacets, backedByScalar))
		r.pending = append(r.pending, tool.name)
	case len(listFacets) == 0:
		r.compliant = append(r.compliant, tool.name)
	case !declaresList && backedByScalar:
		r.violate("%s: declares no list arguments and calls scalar route %s; add it to the scalar allowlist", tool.name, tool.routes[0])
	default:
		r.violate("%s: read-only tool is not list-pagination compliant (missing %s); declare a bounded %s and a continuation argument, or classify it in testdata",
			tool.name, strings.Join(expectedToolPending(declaresList, listFacets, backedByScalar), ", "), limitName)
	}
}

// checkContinuationAlias validates the tool's continuation alias and returns
// its param, or "" when the tool has none or the alias is invalid. A valid
// alias names a declared integer argument with minimum >= 0 that is neither a
// canonical continuation name nor the tool's limit argument.
func checkContinuationAlias(r *toolReport, tool toolSurface, limitName string, l toolLedgers) string {
	alias, ok := l.continuations[tool.name]
	if !ok {
		return ""
	}
	schema, declared := tool.props[alias.Param].(map[string]any)
	minimum, hasMinimum := schema["minimum"].(float64)
	switch {
	case !declared:
		r.violate("%s: continuation alias names %q, which the tool does not declare", tool.name, alias.Param)
	case isCanonicalContinuation(alias.Param):
		r.violate("%s: continuation alias names %q, which already counts as a continuation argument", tool.name, alias.Param)
	case alias.Param == limitName:
		r.violate("%s: continuation alias names %q, which is the tool's limit argument", tool.name, alias.Param)
	case schema["type"] != "integer" || !hasMinimum || minimum < 0:
		r.violate("%s: continuation alias %q must be an integer argument with minimum >= 0", tool.name, alias.Param)
	default:
		return alias.Param
	}
	return ""
}

// expectedToolPending is the facet set a pending row must record: the list
// gaps for a tool that declares any list argument, or backing_route_not_scalar
// for a no-list tool whose route is not proven scalar over HTTP.
func expectedToolPending(declaresList bool, listFacets []string, backedByScalar bool) []string {
	switch {
	case declaresList:
		return listFacets
	case backedByScalar:
		return nil
	default:
		return []string{facetBackingRouteNotScalar}
	}
}

func checkScalarTool(r *toolReport, tool toolSurface, entry scalarTool, declaresList bool, l toolLedgers) {
	if strings.TrimSpace(entry.Reason) == "" {
		r.violate("%s: scalar row has no reason", tool.name)
	}
	if declaresList {
		r.violate("%s: scalar allowlist row declares list arguments; it is a list tool", tool.name)
	}
	if len(tool.routes) != 1 || tool.routes[0] != entry.BackingRoute {
		r.violate("%s: scalar row names backing route %q but the tool calls %v", tool.name, entry.BackingRoute, tool.routes)
	}
	if !l.httpScalar[entry.BackingRoute] {
		r.violate("%s: backing route %q is not on the HTTP scalar allowlist", tool.name, entry.BackingRoute)
	}
}

func checkPendingTool(r *toolReport, name string, recorded, expected []string) {
	switch {
	case len(expected) == 0:
		r.violate("%s: pending row is stale; the tool no longer misses any facet", name)
	case !slices.Equal(recorded, expected):
		r.violate("%s: pending row records %v but the tool measures %v", name, recorded, expected)
	}
}
