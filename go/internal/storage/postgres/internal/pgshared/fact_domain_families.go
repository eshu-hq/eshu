// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// AllDomainFamilies is the closed 8-family fallback for
// DomainFamiliesForFactKinds: when any requested fact kind has no registered
// domain family, the read binds every family so it never errors and never
// drops rows. Order matches allEightFactRecordPartitions.
var AllDomainFamilies = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// AllDomainFamiliesPredicateLiteral is the SQL literal rendering of
// AllDomainFamilies, baked into every facts/store/filtered.go statement as its
// default partition predicate. The shipped consts must stay valid,
// executable SQL as written: sibling readers reuse them raw, so a format
// verb or empty predicate would be a runtime syntax error outside this
// file. Per-call narrowing replaces exactly this text with the derived
// closed-enum list (unknown kinds keep the full 8, a no-op filter).
const AllDomainFamiliesPredicateLiteral = "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'"

// DomainFamiliesForFactKinds resolves the distinct domain families for
// cleaned fact kinds in first-seen order, for the facts_filtered partition
// pruning predicate. Any blank or unregistered kind fails closed to the
// full AllDomainFamilies slice: the read binds every partition instead of
// erroring, and no second query text is needed.
func DomainFamiliesForFactKinds(factKinds []string) []string {
	seen := make(map[string]struct{}, len(factKinds))
	var out []string
	for _, kind := range factKinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			return AllDomainFamilies
		}
		if _, dup := seen[family]; !dup {
			seen[family] = struct{}{}
			out = append(out, family)
		}
	}
	if len(out) == 0 {
		return AllDomainFamilies
	}
	return out
}

// DomainFamilyListLiteral renders families as a closed-enum SQL literal list
// for the facts_filtered partition predicate (#13040): `domain_family IN
// ('code')`. A generic-plan `domain_family = ANY($N::text[])` parameter does
// NOT prune at execution time on Postgres 18 (proven live: all 8 leaves
// scanned), while the baked-in literal prunes at plan time under both auto
// and force_generic_plan. Every value originates from
// facts.DomainFamilyForFactKind or AllDomainFamilies, so interpolation is
// injection-safe by construction; anything else fails closed to the full
// 8-family list on the same single query shape.
func DomainFamilyListLiteral(families []string) string {
	allowed := func(family string) bool {
		for _, known := range AllDomainFamilies {
			if family == known {
				return true
			}
		}
		return false
	}
	quoted := make([]string, 0, len(families))
	for _, family := range families {
		if !allowed(family) {
			return AllDomainFamiliesPredicateLiteral
		}
		quoted = append(quoted, "'"+family+"'")
	}
	if len(quoted) == 0 {
		return AllDomainFamiliesPredicateLiteral
	}
	return strings.Join(quoted, ",")
}

// NarrowDomainFamilyPredicate replaces AllDomainFamiliesPredicateLiteral in
// query with the closed-enum list for families.
func NarrowDomainFamilyPredicate(query string, families []string) string {
	return strings.Replace(query, AllDomainFamiliesPredicateLiteral, DomainFamilyListLiteral(families), 1)
}
