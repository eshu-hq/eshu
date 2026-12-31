// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// TestGenerationRetentionDomainFamilyDriftGuard pins #13121 Slice 5 (updated
// post-#13537 baseline where fact_records.domain_family is NOT NULL and the
// partition key): every fact_kind-pinned fact_records scan in
// generation_retention*.go (chunk predrain prunes, direct content prunes, and
// row-count doomed CTEs) carries a direct `alias.domain_family = 'code'`
// predicate (with no `IS NULL` OR branch that defeats cold-stats partition
// pruning and key-index probes), while generic cross-family generation
// paging/deletion/counting queries carry no domain_family literal filter.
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
		factCodePred     = "fact.domain_family = 'code'"
		retainedCodePred = "retained.domain_family = 'code'"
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
			if got := strings.Count(tc.query, factCodePred); got != tc.wantFactCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, factCodePred, got, tc.wantFactCount)
			}
			if got := strings.Count(tc.query, retainedCodePred); got != tc.wantRetainedCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, retainedCodePred, got, tc.wantRetainedCount)
			}
			if strings.Contains(tc.query, "domain_family IS NULL") {
				t.Errorf("%s: retains pre-NOT-NULL domain_family IS NULL branch (defeats cold-stats partition/key-index plans)", tc.name)
			}
			totalExpectedMentions := tc.wantFactCount + tc.wantRetainedCount
			if got := strings.Count(tc.query, "domain_family"); got != totalExpectedMentions {
				t.Errorf("%s: total domain_family mentions = %d, want %d", tc.name, got, totalExpectedMentions)
			}
			for _, kindPred := range tc.wantKinds {
				if !strings.Contains(tc.query, kindPred) {
					t.Errorf("%s: missing expected fact_kind predicate %q", tc.name, kindPred)
				}
			}
		})
	}

	// Generic cross-family generation counting queries must never name
	// domain_family: they operate across all 8 families.
	crossFamily := map[string]string{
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

	// The chunk page and its delete stay cross-family too, but carry each
	// fact's own domain_family (#13647): the page returns it and the delete
	// matches the partitioned primary key pair. Neither may pin a family.
	pairCarrying := map[string]string{
		"ChunkPageQuery":        ChunkPageQuery,
		"ChunkDeleteFactsQuery": ChunkDeleteFactsQuery,
	}
	for name, query := range pairCarrying {
		t.Run("cross_family/"+name, func(t *testing.T) {
			t.Parallel()
			if singleFamilyFilter.MatchString(query) {
				t.Errorf("%s must stay cross-family: it pins a domain_family literal or NULL", name)
			}
		})
	}
}

// singleFamilyFilter matches a predicate that pins fact_records to one
// family: an equality or IN list against a literal, or a NULL test.
var singleFamilyFilter = regexp.MustCompile(`(?i)domain_family\s*(=|IN\s*\()\s*'|domain_family\s+IS\s+(NOT\s+)?NULL`)
