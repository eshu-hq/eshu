// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestOwnedPackageTargetsDomainFamilyDriftGuard pins Slice 4 of #13121 (Refs
// #11231, #11935): every fact_records scan in owned_package_*.go carries
// (fact.domain_family = 'code' OR fact.domain_family IS NULL) so PostgreSQL 18
// prunes the seven non-code LIST partitions at plan time while pre-524 NULL
// rows still read identically. Each inline fact_kind literal must resolve via
// facts.DomainFamilyForFactKind to the exact family asserted beside it, so a
// kind crossing families fails here instead of silently scanning or dropping
// rows.
func TestOwnedPackageTargetsDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	clockVersioned := listOwnedPackageDependencyTargetsQuery(true, true)
	clockPackage := listOwnedPackageDependencyTargetsQuery(false, false)
	progressVersioned := listOwnedPackageDependencySlotProgressQuery(true, true)
	progressPackage := listOwnedPackageDependencySlotProgressQuery(false, false)

	overlaidClock, err := deriveOwnedPackageOverlaidQuery(clockVersioned, true, 5)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(clock): %v", err)
	}
	overlaidProgress, err := deriveOwnedPackageOverlaidQuery(progressVersioned, true, 9)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(progress): %v", err)
	}

	parts, err := ownedResolverPartsOnce()
	if err != nil {
		t.Fatalf("ownedResolverPartsOnce: %v", err)
	}

	type site struct {
		name  string
		query string
		alias string
		kind  string
		want  string
		count int
	}
	sites := []site{
		{"clock version-specific", clockVersioned, "fact", "content_entity", "code", 1},
		{"clock package-level", clockPackage, "fact", "content_entity", "code", 1},
		{"slot-progress version-specific", progressVersioned, "fact", "content_entity", "code", 1},
		{"slot-progress package-level", progressPackage, "fact", "content_entity", "code", 1},
		{"delta base candidates", ownedPackageBaseCandidatesActiveQuery, "fact", "content_entity", "code", 1},
		{"overlaid clock (active arm + UNION ALL base arm)", overlaidClock, "fact", "content_entity", "code", 2},
		{"overlaid slot-progress (active arm + UNION ALL base arm)", overlaidProgress, "fact", "content_entity", "code", 2},
		{"resolver activeDependencies slice", parts.activeDependencies, "fact", "content_entity", "code", 1},
		{"resolver by-name", ownedResolverByNameQuery(parts), "fact", "content_entity", "code", 1},
		{"resolver swift", ownedResolverSwiftQuery(parts), "fact", "content_entity", "code", 1},
		{"resolver pypi", ownedResolverPyPIQuery(parts), "fact", "content_entity", "code", 1},
		{"resolver sbt binary-artifact", ownedResolverBinaryArtifactQuery(parts), "fact", "content_entity", "code", 1},
	}

	for _, s := range sites {
		resolved, err := facts.DomainFamilyForFactKind(s.kind)
		if err != nil {
			t.Fatalf("%s: DomainFamilyForFactKind(%q): %v", s.name, s.kind, err)
		}
		if resolved != s.want {
			t.Errorf("%s: kind %q resolves to %q, want pinned %q (update the SQL predicate if the kind crossed families)",
				s.name, s.kind, resolved, s.want)
		}
		want := "(" + s.alias + ".domain_family = '" + s.want + "' OR " + s.alias + ".domain_family IS NULL)"
		if got := strings.Count(s.query, want); got != s.count {
			t.Errorf("%s: has %d pruning predicates %q, want %d", s.name, got, want, s.count)
		}
		// A bare strict predicate without the NULL arm would drop pre-524
		// unbackfilled rows; every code predicate must be the OR-NULL form.
		stripped := strings.ReplaceAll(s.query, want, "")
		if strings.Contains(stripped, s.alias+".domain_family = '"+s.want+"'") {
			t.Errorf("%s: keeps a bare strict %s.domain_family predicate without the OR-NULL arm", s.name, s.alias)
		}
	}
}

// TestOwnedPackageTargetsDomainFamilyKeepsFoldedIndexPredicates pins that the
// pruning predicate is purely additive: every pruned scan still carries all
// four conjuncts of the partial predicate of
// fact_records_active_package_dependency_folded_entity_idx (migration 247), so
// the index still matches on fact_records_code.
func TestOwnedPackageTargetsDomainFamilyKeepsFoldedIndexPredicates(t *testing.T) {
	t.Parallel()

	queries := map[string]string{
		"clock":          listOwnedPackageDependencyTargetsQuery(true, true),
		"slot-progress":  listOwnedPackageDependencySlotProgressQuery(true, true),
		"base-candidate": ownedPackageBaseCandidatesActiveQuery,
	}
	for name, query := range queries {
		for _, want := range []string{
			"fact.fact_kind = 'content_entity'",
			"fact.source_system = 'git'",
			"fact.payload->>'entity_type' = 'Variable'",
			"fact.payload->'entity_metadata'->>'config_kind' = 'dependency'",
			"(fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s query missing %q", name, want)
			}
		}
	}
}
