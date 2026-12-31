// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"fmt"
	"strings"
	"testing"

	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const ownedPackageDomainFamilyCodePredicate = "(fact.domain_family = 'code' OR fact.domain_family IS NULL)"

// stripOwnedPackageDomainFamilyPredicate removes the exact #13121 partition
// pruning predicate from a shipped owned-package query so the live PG18
// differential always compares production SQL against production SQL minus
// that predicate, never a hand-copied baseline.
func stripOwnedPackageDomainFamilyPredicate(query string) (string, int) {
	var out strings.Builder
	removed := 0
	for _, line := range strings.SplitAfter(query, "\n") {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "AND " + ownedPackageDomainFamilyCodePredicate:
			removed++
			continue
		case "WHERE " + ownedPackageDomainFamilyCodePredicate:
			removed++
			out.WriteString("WHERE TRUE\n")
			continue
		}
		out.WriteString(line)
	}
	return out.String(), removed
}

// TestOwnedPackageTargetsDomainFamilyDriftGuard pins #13121 (Surface 4)
// partition pruning across every fact_records scan in owned_package_targets.go,
// owned_package_targets_slot_progress.go, and the derived resolver statements
// in owned_package_resolver_sql.go:
//   - content_entity resolves via facts.DomainFamilyForFactKind to "code";
//   - every scan carries (fact.domain_family = 'code' OR fact.domain_family IS NULL)
//     so post-524 PG18 prunes to fact_records_code while pre-524 NULL rows stay
//     visible;
//   - no scan uses a bare fact.domain_family = 'code' filter that would drop
//     pre-524 NULL rows;
//   - stripOwnedPackageDomainFamilyPredicate cleanly removes the predicate for
//     live before/after EXPLAIN comparisons.
func TestOwnedPackageTargetsDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	resolved, err := facts.DomainFamilyForFactKind("content_entity")
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", "content_entity", err)
	}
	if resolved != "code" {
		t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q (update owned-package SQL predicates if content_entity crossed families)",
			"content_entity", resolved, "code")
	}

	parts, err := ownedResolverPartsOnce()
	if err != nil {
		t.Fatalf("ownedResolverPartsOnce: %v", err)
	}
	derivedBaseCandidates, err := factoverlay.DeriveBaseQuery(ownedPackageBaseCandidatesActiveQuery, ownedPackageBaseCandidatesScopeParam)
	if err != nil {
		t.Fatalf("deriveDeltaOverlayBaseQuery: %v", err)
	}
	overlaidClock, err := deriveOwnedPackageOverlaidQuery(ListDependencyTargetsQuery(false, true), true, 5)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(clock): %v", err)
	}
	overlaidProgress, err := deriveOwnedPackageOverlaidQuery(listOwnedPackageDependencySlotProgressQuery(true, true), true, 9)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(slot_progress): %v", err)
	}

	type queryCase struct {
		name      string
		query     string
		wantCount int
	}
	cases := []queryCase{
		{"base_candidates_active", ownedPackageBaseCandidatesActiveQuery, 1},
		{"base_candidates_derived", derivedBaseCandidates, 1},
		{"overlaid_clock", overlaidClock, 2},
		{"overlaid_slot_progress", overlaidProgress, 2},
		{"resolver_by_name", ownedResolverByNameQuery(parts), 1},
		{"resolver_binary_artifact", ownedResolverBinaryArtifactQuery(parts), 1},
		{"resolver_pypi", ownedResolverPyPIQuery(parts), 1},
		{"resolver_swift", ownedResolverSwiftQuery(parts), 1},
	}
	for _, versionSpecific := range []bool{true, false} {
		for _, expandAliases := range []bool{true, false} {
			cases = append(cases,
				queryCase{
					name:      fmt.Sprintf("clock_v%t_a%t", versionSpecific, expandAliases),
					query:     ListDependencyTargetsQuery(versionSpecific, expandAliases),
					wantCount: 1,
				},
				queryCase{
					name:      fmt.Sprintf("slot_progress_v%t_a%t", versionSpecific, expandAliases),
					query:     listOwnedPackageDependencySlotProgressQuery(versionSpecific, expandAliases),
					wantCount: 1,
				},
			)
		}
	}

	bareLiteral := "fact.domain_family = '" + resolved + "'"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Count(tc.query, "FROM fact_records AS fact"); got != tc.wantCount {
				t.Fatalf("%s scans fact_records %d times, want %d:\n%s", tc.name, got, tc.wantCount, tc.query)
			}
			if got := strings.Count(tc.query, ownedPackageDomainFamilyCodePredicate); got != tc.wantCount {
				t.Fatalf("%s has %d occurrences of %q, want %d:\n%s",
					tc.name, got, ownedPackageDomainFamilyCodePredicate, tc.wantCount, tc.query)
			}
			// Every occurrence of fact.domain_family = 'code' must sit inside
			// the NULL-preserving predicate (never a bare equality filter).
			withoutGuarded := strings.ReplaceAll(tc.query, ownedPackageDomainFamilyCodePredicate, "")
			if strings.Contains(withoutGuarded, bareLiteral) {
				t.Fatalf("%s contains bare %q without OR fact.domain_family IS NULL:\n%s", tc.name, bareLiteral, tc.query)
			}
			stripped, removed := stripOwnedPackageDomainFamilyPredicate(tc.query)
			if removed != tc.wantCount {
				t.Fatalf("%s stripped %d predicates, want %d", tc.name, removed, tc.wantCount)
			}
			if stripped == tc.query || strings.Contains(stripped, "domain_family") {
				t.Fatalf("%s stripped query still references domain_family:\n%s", tc.name, stripped)
			}
		})
	}
}
