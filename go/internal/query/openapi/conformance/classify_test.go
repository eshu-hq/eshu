// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// repoRoot is the repository root relative to this package directory; scalar
// bound citations are repo-relative paths resolved against it.
const repoRoot = "../../../../.."

// report is the classification of every operation in one document.
type report struct {
	compliant  []string
	scalar     []string
	pending    []string
	mutation   []string
	violations []string
}

// violate records one gate failure.
func (r *report) violate(format string, args ...any) {
	r.violations = append(r.violations, fmt.Sprintf(format, args...))
}

// classify places every operation of doc in exactly one bucket: mutation
// (skipped, from the ownership channel), compliant, scalar allowlist, or
// pending ledger. Anything else is a violation. It never consults a route's
// name: a route is scalar only because the allowlist says so and the spec
// agrees it declares no list facet.
func classify(doc document, ownership map[string]string, l ledgers) report {
	var r report
	ops := doc.operations()
	checkOwnershipCoverage(&r, ops, ownership)
	checkLedgerKeys(&r, ops, ownership, l)
	keys := make([]string, 0, len(ops))
	for key := range ops {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if ownership[key] != channelRead {
			if ownership[key] == channelMutation {
				r.mutation = append(r.mutation, key)
			}
			continue
		}
		classifyRead(&r, doc, ops[key], l)
	}
	return r
}

// checkOwnershipCoverage fails closed on a spec operation with no ownership
// row or an unknown channel, and on an ownership row with no spec operation
// other than the named spec-less routes.
func checkOwnershipCoverage(r *report, ops map[string]operation, ownership map[string]string) {
	for key := range ops {
		switch channel, ok := ownership[key]; {
		case !ok:
			r.violate("%s: in the OpenAPI spec but has no row in testdata/route_channels.json", key)
		case channel != channelRead && channel != channelMutation:
			r.violate("%s: unknown ownership channel %q", key, channel)
		}
	}
	for route := range ownership {
		if _, ok := ops[route]; !ok && !slices.Contains(specLessRoutes, route) {
			r.violate("%s: has an ownership row but no OpenAPI operation", route)
		}
	}
}

// checkLedgerKeys fails on stale ledger rows, rows naming mutation routes,
// and a route listed in both the allowlist and the pending ledger.
func checkLedgerKeys(r *report, ops map[string]operation, ownership map[string]string, l ledgers) {
	check := func(ledger, key string) {
		if _, ok := ops[key]; !ok {
			r.violate("%s: stale %s row, no such OpenAPI operation", key, ledger)
		} else if ownership[key] != channelRead {
			r.violate("%s: %s row names a %s route; only read routes are gated", key, ledger, ownership[key])
		}
	}
	for key := range l.scalar {
		check("scalar allowlist", key)
		if _, both := l.pending[key]; both {
			r.violate("%s: listed in both the scalar allowlist and the pending ledger", key)
		}
	}
	for key := range l.pending {
		check("pending ledger", key)
	}
	for key, alias := range l.aliases {
		check("limit alias", key)
		if strings.TrimSpace(alias.Reason) == "" || alias.Param == "" {
			r.violate("%s: limit alias needs a param and a reason", key)
		}
	}
	for key, alias := range l.continuations {
		check("continuation alias", key)
		if strings.TrimSpace(alias.Reason) == "" || alias.Param == "" {
			r.violate("%s: continuation alias needs a param and a reason", key)
		}
	}
}

// classifyRead measures one read operation and checks it against its
// ledger row.
func classifyRead(r *report, doc document, op operation, l ledgers) {
	key := op.key()
	inputs := doc.inputs(op)
	limitName := defaultLimitName
	if alias, ok := l.aliases[key]; ok {
		limitName = alias.Param
		if _, declared := inputs[limitName]; !declared {
			r.violate("%s: limit alias names %q, which the operation does not declare", key, limitName)
		}
	}
	contAlias := checkContinuationAlias(r, key, inputs, limitName, l)
	listFacets := measureListFacets(doc, op, inputs, limitName, contAlias)
	declaresList := declaresListFacet(doc, op, inputs, limitName, contAlias)
	arrays := doc.arrayProperties(op)
	entry, isScalar := l.scalar[key]
	recorded, isPending := l.pending[key]
	switch {
	case isScalar:
		checkScalar(r, key, entry, declaresList, arrays)
		r.scalar = append(r.scalar, key)
	case isPending:
		checkPending(r, key, recorded, expectedPending(declaresList, listFacets, arrays))
		r.pending = append(r.pending, key)
	case len(listFacets) == 0:
		r.compliant = append(r.compliant, key)
	default:
		r.violate("%s: read route is not list-pagination compliant (missing %s); add the bounded %s, a continuation input, and a PaginationMetadata response, or classify it in testdata", key, strings.Join(expectedPending(declaresList, listFacets, arrays), ", "), limitName)
	}
}

// checkContinuationAlias validates the route's continuation alias and returns
// its param, or "" when the route has none or the alias is invalid. A valid
// alias names a declared integer input with minimum >= 0 that is neither a
// canonical continuation name nor the route's limit input.
func checkContinuationAlias(r *report, key string, inputs map[string]map[string]any, limitName string, l ledgers) string {
	alias, ok := l.continuations[key]
	if !ok {
		return ""
	}
	schema, declared := inputs[alias.Param]
	minimum, hasMinimum := number(schema["minimum"])
	switch {
	case !declared:
		r.violate("%s: continuation alias names %q, which the operation does not declare", key, alias.Param)
	case isCanonicalContinuation(alias.Param):
		r.violate("%s: continuation alias names %q, which already counts as a continuation input", key, alias.Param)
	case alias.Param == limitName:
		r.violate("%s: continuation alias names %q, which is the route's limit input", key, alias.Param)
	case schema["type"] != "integer" || !hasMinimum || minimum < 0:
		r.violate("%s: continuation alias %q must be an integer input with minimum >= 0", key, alias.Param)
	default:
		return alias.Param
	}
	return ""
}

// measureListFacets returns the sorted facets the operation is missing from
// the full list contract; nil means compliant.
func measureListFacets(doc document, op operation, inputs map[string]map[string]any, limitName, contAlias string) []string {
	out := limitFacets(inputs, limitName)
	if continuationInput(inputs, contAlias) == "" {
		out = append(out, facetContinuationAbsent)
	}
	if !doc.documentsPagination(op) {
		out = append(out, facetResponsePagination)
	}
	return sortedCopy(out)
}

// declaresListFacet reports whether the operation declares any piece of list
// pagination: the limit input, a continuation input, or a top-level
// pagination response property of any shape.
func declaresListFacet(doc document, op operation, inputs map[string]map[string]any, limitName, contAlias string) bool {
	if _, ok := inputs[limitName]; ok {
		return true
	}
	if continuationInput(inputs, contAlias) != "" {
		return true
	}
	_, ok := doc.rawProperties(doc.okSchema(op))["pagination"]
	return ok
}

// expectedPending is the facet set a pending row must record: the measured
// list gaps for a list route, or nested_array_bound_unproven for a route that
// declares nothing list-like but returns arrays whose bound nobody has cited.
func expectedPending(declaresList bool, listFacets, arrays []string) []string {
	if declaresList {
		return listFacets
	}
	if len(arrays) > 0 {
		return []string{facetNestedArrayUnproven}
	}
	return nil
}

// checkScalar enforces an allowlist row: a known category, a reason, no
// declared list facet, the exact measured arrays, and a valid bound citation
// when arrays exist.
func checkScalar(r *report, key string, entry scalarEntry, declaresList bool, arrays []string) {
	if !slices.Contains(scalarCategories, entry.Category) {
		r.violate("%s: scalar category %q is not one of %v", key, entry.Category, scalarCategories)
	}
	if strings.TrimSpace(entry.Reason) == "" {
		r.violate("%s: scalar row has no reason", key)
	}
	if declaresList {
		r.violate("%s: scalar allowlist row declares list pagination; it is a list route, move it to the pending ledger or make it compliant", key)
	}
	if !slices.Equal(sortedCopy(entry.Arrays), arrays) {
		r.violate("%s: scalar row pins arrays %v but the 200 schema has %v", key, entry.Arrays, arrays)
	}
	if len(arrays) > 0 {
		if err := checkCitation(entry.Bound); err != nil {
			r.violate("%s: array-bearing scalar row needs a bound citation: %v", key, err)
		}
	}
}

// checkPending enforces an exact facet match, so fixing any facet forces the
// row to shrink and a fully fixed row must be deleted.
func checkPending(r *report, key string, recorded, expected []string) {
	switch {
	case len(expected) == 0:
		r.violate("%s: pending row is stale; the route no longer misses any facet (delete the row, or move a no-array scalar route to the scalar allowlist)", key)
	case !slices.Equal(recorded, expected):
		r.violate("%s: pending row records %v but the route measures %v", key, recorded, expected)
	}
}

// checkCitation requires "path:line" naming an existing repo file with at
// least that many lines, or "path#Symbol" naming an existing repo file that
// contains the symbol identifier. The symbol form is preferred for new rows:
// the doc-citations gate rejects branch-added raw line citations, while a
// symbol anchor stays valid across edits that keep the symbol.
func checkCitation(citation string) error {
	if path, symbol, ok := strings.Cut(citation, "#"); ok {
		if path == "" || symbol == "" {
			return fmt.Errorf("want repo-relative path#Symbol, got %q", citation)
		}
		raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(repoRoot), filepath.FromSlash(path)))
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(symbol) + `\b`).Match(raw) {
			return fmt.Errorf("%s does not contain symbol %q named by the citation", path, symbol)
		}
		return nil
	}
	path, lineText, ok := strings.Cut(citation, ":")
	if !ok || path == "" {
		return fmt.Errorf("want repo-relative path:line or path#Symbol, got %q", citation)
	}
	line, err := strconv.Atoi(lineText)
	if err != nil || line < 1 {
		return fmt.Errorf("bad line in %q", citation)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(repoRoot), filepath.FromSlash(path)))
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if lines := strings.Count(string(raw), "\n") + 1; line > lines {
		return fmt.Errorf("%s has %d lines, citation names line %d", path, lines, line)
	}
	return nil
}
