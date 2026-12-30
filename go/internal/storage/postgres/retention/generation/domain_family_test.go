// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// TestGenerationRetentionDomainFamilyDriftGuard pins #13121 Slice 5: every
// fact_kind-pinned fact_records scan in generation_retention*.go (chunk
// predrain prunes, direct content prunes, and row-count doomed CTEs) carries
// a NULL-safe `(alias.domain_family = 'code' OR alias.domain_family IS NULL)`
// predicate whose family matches facts.DomainFamilyForFactKind, while generic
// cross-family generation paging/deletion/counting queries carry no
// domain_family filter.
func TestGenerationRetentionDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"file", "content_entity"} {
		resolved, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if resolved != "code" {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", kind, resolved, "code")
		}
	}

	const (
		factCodeNullSafe     = "(fact.domain_family = 'code' OR fact.domain_family IS NULL)"
		retainedCodeNullSafe = "(retained.domain_family = 'code' OR retained.domain_family IS NULL)"
	)

	pruned := []struct {
		name              string
		query             string
		wantFactCount     int
		wantRetainedCount int
		wantKinds         []string
	}{
		{
			name:              "ChunkPruneFilesQuery",
			query:             ChunkPruneFilesQuery,
			wantFactCount:     0,
			wantRetainedCount: 1,
			wantKinds:         []string{"retained.fact_kind = 'file'"},
		},
		{
			name:              "ChunkPruneEntitiesQuery",
			query:             ChunkPruneEntitiesQuery,
			wantFactCount:     0,
			wantRetainedCount: 1,
			wantKinds:         []string{"retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "PruneContentFileReferencesForGenerationsQuery",
			query:             PruneContentFileReferencesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "PruneContentFilesForGenerationsQuery",
			query:             PruneContentFilesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "PruneContentEntitiesForGenerationsQuery",
			query:             PruneContentEntitiesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'content_entity'", "retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "RowCountsQuery",
			query:             RowCountsQuery,
			wantFactCount:     2,
			wantRetainedCount: 2,
			wantKinds: []string{
				"fact.fact_kind = 'file'",
				"retained.fact_kind = 'file'",
				"fact.fact_kind = 'content_entity'",
				"retained.fact_kind = 'content_entity'",
			},
		},
		{
			name:              "rowCountCache.DoomedFilesQuery",
			query:             RowCountCacheQueries.DoomedFilesQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "rowCountCache.DoomedEntitiesQuery",
			query:             RowCountCacheQueries.DoomedEntitiesQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'content_entity'", "retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "statements.LiveContentFactFlagsQuery",
			query:             statements.LiveContentFactFlagsQuery,
			wantFactCount:     1,
			wantRetainedCount: 0,
			wantKinds:         []string{"fact.fact_kind IN ('file', 'content_entity')"},
		},
	}

	for _, tc := range pruned {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Count(tc.query, factCodeNullSafe); got != tc.wantFactCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, factCodeNullSafe, got, tc.wantFactCount)
			}
			if got := strings.Count(tc.query, retainedCodeNullSafe); got != tc.wantRetainedCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, retainedCodeNullSafe, got, tc.wantRetainedCount)
			}
			// Every domain_family mention must be part of a NULL-safe OR clause
			// so pre-524 NULL rows stay visible and protect retained content.
			totalExpectedMentions := 2 * (tc.wantFactCount + tc.wantRetainedCount)
			if got := strings.Count(tc.query, "domain_family"); got != totalExpectedMentions {
				t.Errorf("%s: total domain_family mentions = %d, want %d (no bare domain_family filters allowed)", tc.name, got, totalExpectedMentions)
			}
			for _, kindPred := range tc.wantKinds {
				if !strings.Contains(tc.query, kindPred) {
					t.Errorf("%s: missing expected fact_kind predicate %q", tc.name, kindPred)
				}
			}
		})
	}

	// Generic cross-family generation paging/deletion/counting queries must
	// never filter by domain_family: they operate across all 8 families.
	crossFamily := map[string]string{
		"ChunkPageQuery":           ChunkPageQuery,
		"ChunkDeleteFactsQuery":    ChunkDeleteFactsQuery,
		"rowCountCache.OwnedQuery": RowCountCacheQueries.OwnedQuery,
	}
	for name, query := range crossFamily {
		t.Run("cross_family/"+name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(query, "domain_family") {
				t.Errorf("%s must stay cross-family and not filter by domain_family", name)
			}
		})
	}
}
