// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
)

func TestWave2HotQueriesDomainFamilyPruningAndDrift(t *testing.T) {
	t.Parallel()

	t.Run("reducer_graph_drain_repository_pruned_and_empty_check_unfiltered", func(t *testing.T) {
		t.Parallel()
		family, err := facts.DomainFamilyForFactKind("repository")
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(repository): %v", err)
		}
		if family != "code" {
			t.Fatalf("DomainFamilyForFactKind(repository) = %q, want code", family)
		}

		const codePredicate = "AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)"
		for name, query := range map[string]string{
			"observer.UncommittedCanonicalCodeScopesQuery":      observer.UncommittedCanonicalCodeScopesQuery,
			"observer.UncommittedCanonicalCodeScopeSampleQuery": observer.UncommittedCanonicalCodeScopeSampleQuery,
		} {
			if got := strings.Count(query, codePredicate); got != 1 {
				t.Fatalf("%s count(%q) = %d, want 1 (Branch 1 only; Branch 2 must stay cross-family)\n%s",
					name, codePredicate, got, query)
			}
		}

		// Branch 2 checks whether ANY fact across ANY domain family is committed
		// for the code scope's active generation; it must remain unfiltered so a
		// non-code fact (e.g. documentation or supply_chain) still releases the
		// "no facts emitted yet" arm.
		idx := strings.Index(observer.UncommittedCanonicalCodeScopePredicate, "NOT EXISTS (")
		if idx < 0 {
			t.Fatalf("observer.UncommittedCanonicalCodeScopePredicate missing Branch 2 NOT EXISTS")
		}
		// Locate the second NOT EXISTS (inside OR (...)).
		orIdx := strings.Index(observer.UncommittedCanonicalCodeScopePredicate, "OR (")
		if orIdx < 0 {
			t.Fatalf("observer.UncommittedCanonicalCodeScopePredicate missing OR branch")
		}
		branch2 := observer.UncommittedCanonicalCodeScopePredicate[orIdx:]
		if strings.Contains(branch2, "domain_family") {
			t.Fatalf("observer.UncommittedCanonicalCodeScopePredicate Branch 2 must NOT filter domain_family:\n%s", branch2)
		}
	})

	t.Run("relationship_backstop_latest_producer_identity_pruned_to_three_families", func(t *testing.T) {
		t.Parallel()
		expected := []string{"cloud_infra", "code", "kubernetes_runtime"}
		gotFamilies := map[string]struct{}{}
		for _, kind := range []string{
			"oci_registry.image_tag_observation",
			"oci_registry.image_manifest",
			"oci_registry.image_index",
			"aws_image_reference",
			"azure_image_reference",
			"gcp_image_reference",
			"aws_relationship",
			"content_entity",
			"file",
		} {
			fam, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
			}
			gotFamilies[fam] = struct{}{}
		}
		got := make([]string, 0, len(gotFamilies))
		for fam := range gotFamilies {
			got = append(got, fam)
		}
		slices.Sort(got)
		if !slices.Equal(got, expected) {
			t.Fatalf("identityFactFilterSQL derived families = %v, want %v", got, expected)
		}

		const identityPredicate = "AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)"
		query := pgrel.LatestProducerIdentityActivationAtSQL
		if !strings.Contains(query, identityPredicate) {
			t.Fatalf("latestProducerIdentityActivationAtSQL missing %q:\n%s", identityPredicate, query)
		}
	})

	t.Run("container_image_ci_all_three_scans_pruned_to_kubernetes_runtime", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"ci.run", "ci.artifact"} {
			fam, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
			}
			if fam != "kubernetes_runtime" {
				t.Fatalf("DomainFamilyForFactKind(%q) = %q, want kubernetes_runtime", kind, fam)
			}
		}

		const ciPredicate = "AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)"
		query := listActiveContainerImageCIFactsQuery
		if got := strings.Count(query, ciPredicate); got != 3 {
			t.Fatalf("listActiveContainerImageCIFactsQuery count(%q) = %d, want 3 (owned_runs, ci.run arm, ci.artifact arm)\n%s",
				ciPredicate, got, query)
		}
		if got := strings.Count(query, "FROM fact_records AS fact"); got != 3 {
			t.Fatalf("listActiveContainerImageCIFactsQuery FROM fact_records count = %d, want 3", got)
		}
	})
}
