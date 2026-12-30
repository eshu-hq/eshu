// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestIdentityEpochAndPageDomainFamilyDriftGuard pins #13121 Surface 1:
// every fact_records scan in facts_active_container_image_identity.go
// (listActiveContainerImageIdentityFactsQuery and probeIdentityEpochQuery, plus
// the derived reopen-gate and OCI-only queries) must carry the exact
// domain_family partition-pruning predicate derived from
// facts.DomainFamilyForFactKind over every fact_kind in identityFactFilterSQL,
// with the pre-524 NULL fallback so nullable pre-cutover rows stay visible.
func TestIdentityEpochAndPageDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	if err := checkFilterDerivationCoversEveryMention(identityFactFilterSQL); err != nil {
		t.Fatalf("identityFactFilterSQL failed fail-closed kind derivation: %v", err)
	}
	kinds := producerEvidenceFactKindsFromFilter(identityFactFilterSQL)
	if len(kinds) == 0 {
		t.Fatal("derived zero fact_kinds from identityFactFilterSQL")
	}

	familySet := make(map[string]struct{}, 3)
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		familySet[family] = struct{}{}
	}
	derivedFamilies := make([]string, 0, len(familySet))
	for family := range familySet {
		derivedFamilies = append(derivedFamilies, family)
	}
	slices.Sort(derivedFamilies)

	wantFamilies := []string{"cloud_infra", "code", "kubernetes_runtime"}
	if !slices.Equal(derivedFamilies, wantFamilies) {
		t.Fatalf("derived domain_family set for identityFactFilterSQL = %v, want %v (update SQL pruning predicate if identity kinds crossed families)",
			derivedFamilies, wantFamilies)
	}

	quoted := make([]string, len(derivedFamilies))
	for i, fam := range derivedFamilies {
		quoted[i] = "'" + fam + "'"
	}
	wantPredicate := "(fact.domain_family IN (" + strings.Join(quoted, ", ") + ") OR fact.domain_family IS NULL)"

	queries := []struct {
		name string
		sql  string
	}{
		{"listActiveContainerImageIdentityFactsQuery", listActiveContainerImageIdentityFactsQuery},
		{"probeIdentityEpochQuery", probeIdentityEpochQuery},
		{"listContainerIdentityReopenCandidatesQuery", reopen.ListContainerIdentityReopenCandidatesQuery},
		{"listActiveKubernetesCorrelationOCISourceFactsQuery", listActiveKubernetesCorrelationOCISourceFactsQuery},
		{"probeKubernetesCorrelationOCIEpochQuery", probeKubernetesCorrelationOCIEpochQuery},
		{"listKubernetesCorrelationReopenCandidatesQuery", reopen.ListKubernetesCorrelationReopenCandidatesQuery},
	}
	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			factScans := strings.Count(tc.sql, "fact_records AS fact")
			if factScans == 0 {
				t.Fatalf("%s has no fact_records AS fact scan", tc.name)
			}
			gotCount := strings.Count(tc.sql, wantPredicate)
			if gotCount != factScans {
				t.Fatalf("%s has %d occurrences of %q for %d fact_records scans:\n%s",
					tc.name, gotCount, wantPredicate, factScans, tc.sql)
			}
		})
	}
}
