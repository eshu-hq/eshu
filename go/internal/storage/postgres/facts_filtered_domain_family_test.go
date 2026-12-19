// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestFactsFilteredDomainFamilyDerivation pins the #13040 family threading
// in facts_filtered.go: ListFactsByKind computes the distinct domain
// families ONCE via facts.DomainFamilyForFactKind (first-seen order) and
// threads that slice into the first page, the tail-keys scan, and the PK
// hydration chunk. Any unregistered kind fails closed to the full 8-family
// slice so the read never errors and never drops rows.
func TestFactsFilteredDomainFamilyDerivation(t *testing.T) {
	t.Parallel()

	t.Run("distinct_first_seen_order", func(t *testing.T) {
		t.Parallel()
		got := domainFamiliesForFactKinds([]string{"file", "content_entity", "repository", "file"})
		want := []string{"code"}
		if !slices.Equal(got, want) {
			t.Fatalf("domainFamiliesForFactKinds() = %v, want %v", got, want)
		}
		got = domainFamiliesForFactKinds([]string{"file", "vulnerability.cve", "reducer_sbom_attestation_attachment"})
		want = []string{"code", "supply_chain", "reducer_derived"}
		if !slices.Equal(got, want) {
			t.Fatalf("domainFamiliesForFactKinds() = %v, want %v (first-seen order)", got, want)
		}
	})

	t.Run("single_kind_matches_registry", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"file", "content_entity", "vulnerability.cve", "sbom.component", "reducer_sbom_attestation_attachment"} {
			resolved, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
			}
			got := domainFamiliesForFactKinds([]string{kind})
			if !slices.Equal(got, []string{resolved}) {
				t.Fatalf("domainFamiliesForFactKinds([%q]) = %v, want [%q]", kind, got, resolved)
			}
		}
	})

	t.Run("unknown_kind_falls_back_to_all_eight", func(t *testing.T) {
		t.Parallel()
		if len(allDomainFamilies) != 8 {
			t.Fatalf("len(allDomainFamilies) = %d, want 8", len(allDomainFamilies))
		}
		distinct := map[string]struct{}{}
		for _, family := range facts.AllFactKindDomainFamilies() {
			distinct[string(family)] = struct{}{}
		}
		if len(distinct) != 8 {
			t.Fatalf("registry has %d distinct families, want 8", len(distinct))
		}
		for family := range distinct {
			if !slices.Contains(allDomainFamilies, family) {
				t.Fatalf("allDomainFamilies = %v, missing registry family %q", allDomainFamilies, family)
			}
		}
		for _, kinds := range [][]string{
			{"no.such.kind"},
			{"file", "no.such.kind"},
			{"", "   "},
		} {
			got := domainFamiliesForFactKinds(kinds)
			if !slices.Equal(got, allDomainFamilies) {
				t.Fatalf("domainFamiliesForFactKinds(%v) = %v, want full allDomainFamilies fallback (never an error)", kinds, got)
			}
		}
	})
}

// TestFactsFilteredQueriesCarryDomainFamilyPredicate pins the closed-enum
// literal `domain_family IN (...)` predicate on all FIVE facts_filtered.go
// statements (#13040 arbiter amendment): a generic-plan
// `domain_family = ANY($N::text[])` parameter does NOT prune at execution
// time on Postgres 18 (proven live: all 8 leaves scanned), while the
// baked-in literal prunes at plan time under both auto and
// force_generic_plan. Existing $1..$k parameters stay unrenumbered and the
// WHERE scope_id = / WHERE fact_id = anchors stay byte-identical so the
// protected static-snapshot variants inherit the predicate. The shipped
// consts bake the full 8-family list so they stay valid, executable SQL as
// written for sibling readers that reuse them raw; per-call narrowing
// replaces exactly that text.
func TestFactsFilteredQueriesCarryDomainFamilyPredicate(t *testing.T) {
	t.Parallel()

	familyPredicate := "AND domain_family IN (" + allDomainFamiliesPredicateLiteral + ")"

	cases := []struct {
		name      string
		query     string
		protected string
		anchors   []string
	}{
		{
			"listFactsByKindQuery", listFactsByKindQuery, protectedStaticFactsByKindQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = ANY($3::text[])", "LIMIT $4"},
		},
		{
			"listFactsByKindTailKeysQuery", listFactsByKindTailKeysQuery, protectedStaticFactsByKindTailKeysQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = ANY($3::text[])", "AND (observed_at, fact_id) > ($4::timestamptz, $5::text)"},
		},
		{
			"hydrateFactsByIDsQuery", hydrateFactsByIDsQuery, protectedStaticHydrateFactsByIDsQuery,
			[]string{"WHERE fact_id = ANY($1::text[])", "AND (scope_id || '') = $2", "AND (generation_id || '') = $3"},
		},
		{
			"listFactsByKindAndPayloadValueQuery", listFactsByKindAndPayloadValueQuery, protectedStaticFactsByPayloadQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = $3", "AND payload ->> $4 = ANY($5::text[])", "LIMIT $6"},
		},
		{
			"listFactsByKindAndPayloadValueCursorQuery", listFactsByKindAndPayloadValueCursorQuery, protectedStaticFactsByPayloadCursorQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = $3", "AND payload ->> $4 = ANY($5::text[])", "AND (observed_at, fact_id) > ($6::timestamptz, $7::text)", "LIMIT $8"},
		},
	}
	for _, tc := range cases {
		if got := strings.Count(tc.query, familyPredicate); got != 1 {
			t.Errorf("%s: has %d occurrences of %q, want exactly 1", tc.name, got, familyPredicate)
		}
		if strings.Contains(tc.query, "domain_family = ANY(") {
			t.Errorf("%s: still carries the generic-plan ANY parameter, which does not prune at execution time", tc.name)
		}
		for _, anchor := range tc.anchors {
			if !strings.Contains(tc.query, anchor) {
				t.Errorf("%s: anchor %q moved or renumbered (existing $1..$k parameters must stay put)", tc.name, anchor)
			}
		}
		if !strings.Contains(tc.protected, familyPredicate) {
			t.Errorf("%s: protected static variant did not inherit %q", tc.name, familyPredicate)
		}
		// The protected variants rewrite the WHERE anchor itself via
		// strings.Replace ("WHERE scope_id =" -> "WHERE <predicate> AND
		// scope_id ="), so only the predicate plus the surviving "AND ..."
		// tail of each anchor must remain.
		for _, anchor := range tc.anchors {
			tail := anchor
			if i := strings.Index(anchor, "WHERE "); i >= 0 {
				tail = "AND " + anchor[i+len("WHERE "):]
			}
			if !strings.Contains(tc.protected, tail) {
				t.Errorf("%s: protected static variant lost anchor tail %q", tc.name, tail)
			}
		}
		// The narrowed statement binds a closed-enum literal, never a
		// parameter or format verb: the raw const must already be valid SQL
		// for sibling readers that reuse it without narrowing.
		if strings.Contains(tc.query, "%s") || strings.Contains(tc.protected, "%s") {
			t.Errorf("%s: query text carries a format verb, which is a runtime syntax error for raw reuse", tc.name)
		}
		narrowed := strings.Replace(tc.query, allDomainFamiliesPredicateLiteral, "'code','supply_chain'", 1)
		if !strings.Contains(narrowed, "AND domain_family IN ('code','supply_chain')") {
			t.Errorf("%s: narrowed statement missing the literal predicate:\n%s", tc.name, narrowed)
		}
	}
	if allDomainFamiliesPredicateLiteral != "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'" {
		t.Errorf("allDomainFamiliesPredicateLiteral = %q, want the allDomainFamilies rendering in registry order", allDomainFamiliesPredicateLiteral)
	}
}

// TestDomainFamilyListLiteralRendering pins the closed-enum literal the
// facts_filtered statements interpolate: exact quoting, first-seen order,
// and fail-closed full-8 fallback for empty or unregistered input.
func TestDomainFamilyListLiteralRendering(t *testing.T) {
	t.Parallel()

	if got, want := domainFamilyListLiteral([]string{"code"}), "'code'"; got != want {
		t.Fatalf("single family literal = %q, want %q", got, want)
	}
	if got, want := domainFamilyListLiteral([]string{"code", "supply_chain", "code"}), "'code','supply_chain','code'"; got != want {
		t.Fatalf("multi family literal = %q, want %q", got, want)
	}
	full := "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'"
	for _, bad := range [][]string{nil, {}, {"code", "nope"}, {"'; DROP TABLE fact_records; --"}} {
		if got := domainFamilyListLiteral(bad); got != full {
			t.Fatalf("domainFamilyListLiteral(%v) = %q, want full 8-family fallback %q", bad, got, full)
		}
	}
}
