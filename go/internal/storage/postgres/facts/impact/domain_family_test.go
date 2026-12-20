// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func expectedDomainFamilyPredicate(t *testing.T, kinds []string) string {
	t.Helper()
	seen := make(map[string]struct{}, len(kinds))
	var families []string
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	slices.Sort(families)
	if len(families) == 1 {
		return "fact.domain_family = '" + families[0] + "'"
	}
	quoted := make([]string, 0, len(families))
	for _, family := range families {
		quoted = append(quoted, "'"+family+"'")
	}
	return "fact.domain_family IN (" + strings.Join(quoted, ", ") + ")"
}

// TestEveryBranchCarriesDerivedDomainFamilyPredicate pins #13035: every
// statement in Branches() and ProtectedStaticBranches() must carry the exact
// fact.domain_family partition-pruning predicate derived from
// facts.DomainFamilyForFactKind for its kinds, including all three
// fact_records subqueries of file_repo_id.
func TestEveryBranchCarriesDerivedDomainFamilyPredicate(t *testing.T) {
	t.Parallel()

	for label, branches := range map[string][]Branch{
		"Branches":                Branches(),
		"ProtectedStaticBranches": ProtectedStaticBranches(),
	} {
		for _, branch := range branches {
			want := expectedDomainFamilyPredicate(t, branch.Kinds)
			wantOccurrences := strings.Count(branch.SQL, "FROM fact_records AS fact")
			if wantOccurrences == 0 {
				t.Errorf("%s/%s: expected at least one FROM fact_records AS fact", label, branch.Name)
				continue
			}
			gotOccurrences := strings.Count(branch.SQL, want)
			if gotOccurrences != wantOccurrences {
				t.Errorf("%s/%s: %q appears %d times, want %d (once per FROM fact_records AS fact):\n%s",
					label, branch.Name, want, gotOccurrences, wantOccurrences, branch.SQL)
			}
		}
	}
}

// TestDomainFamilyPredicateHandlesSingleMultiAndUnmappedKinds pins the helper
// contract: single-family kind sets emit equality, multi-family sets emit a
// deterministically sorted IN list, empty or unmapped kind sets fail closed,
// and mustDomainFamilyPredicate panics on unmapped kinds.
func TestDomainFamilyPredicateHandlesSingleMultiAndUnmappedKinds(t *testing.T) {
	t.Parallel()

	gotSingle, err := domainFamilyPredicate("fact.domain_family", []string{KindCVE, KindAffectedPackage})
	if err != nil {
		t.Fatalf("single-family error = %v, want nil", err)
	}
	if want := "fact.domain_family = 'supply_chain'"; gotSingle != want {
		t.Fatalf("single-family predicate = %q, want %q", gotSingle, want)
	}

	gotMulti, err := domainFamilyPredicate("fact.domain_family", []string{KindCVE, KindFile, KindPackageConsumption, KindOCIImageManifest})
	if err != nil {
		t.Fatalf("multi-family error = %v, want nil", err)
	}
	if want := "fact.domain_family IN ('code', 'kubernetes_runtime', 'reducer_derived', 'supply_chain')"; gotMulti != want {
		t.Fatalf("multi-family predicate = %q, want %q", gotMulti, want)
	}

	if _, err := domainFamilyPredicate("fact.domain_family", nil); err == nil {
		t.Fatal("empty kind list error = nil, want non-nil")
	}

	if _, err := domainFamilyPredicate("fact.domain_family", []string{KindCVE, "unknown.unmapped_kind"}); !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("unmapped kind error = %v, want wrapping ErrUnknownFactDomainFamily", err)
	}

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("mustDomainFamilyPredicate did not panic on unmapped kind")
		}
		err, ok := r.(error)
		if !ok || !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("mustDomainFamilyPredicate panic = %T (%v), want error wrapping ErrUnknownFactDomainFamily", r, r)
		}
	}()
	_ = mustDomainFamilyPredicate("fact.domain_family", []string{"unknown.unmapped_kind"})
}

// TestMustValidateKindsDomainFamiliesWrapsUnknownKind pins that startup
// validation panics with an error wrapping ErrUnknownFactDomainFamily if a
// registered impact kind lacks a domain_family mapping.
func TestMustValidateKindsDomainFamiliesWrapsUnknownKind(t *testing.T) {
	t.Parallel()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("mustValidateKindsDomainFamilies did not panic on unmapped kind")
		}
		err, ok := r.(error)
		if !ok || !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("mustValidateKindsDomainFamilies panic = %T (%v), want error wrapping ErrUnknownFactDomainFamily", r, r)
		}
	}()
	mustValidateKindsDomainFamilies([]KindInfo{{Kind: "unknown.unmapped_kind"}})
}

// TestPayloadPageSQLCarriesScalarDomainFamilyPredicate pins #13035: both
// PayloadPageSQL and PayloadPageOrderedSQL bind a scalar domain_family ($2)
// alongside fact_id = ANY($1::text[]) so PG18 prunes to one leaf partition in
// both plan_cache_mode = auto and force_generic_plan.
func TestPayloadPageSQLCarriesScalarDomainFamilyPredicate(t *testing.T) {
	t.Parallel()

	for name, sqlText := range map[string]string{
		"PayloadPageSQL":        PayloadPageSQL,
		"PayloadPageOrderedSQL": PayloadPageOrderedSQL,
	} {
		for _, want := range []string{
			"WHERE fact.domain_family = $2",
			"AND fact.fact_id = ANY($1::text[])",
		} {
			if !strings.Contains(sqlText, want) {
				t.Errorf("%s missing %q:\n%s", name, want, sqlText)
			}
		}
	}
	if !strings.Contains(PayloadPageOrderedSQL, "ORDER BY convert_to(fact.fact_id, 'UTF8')") {
		t.Errorf("PayloadPageOrderedSQL lost byte-order ORDER BY:\n%s", PayloadPageOrderedSQL)
	}
}
