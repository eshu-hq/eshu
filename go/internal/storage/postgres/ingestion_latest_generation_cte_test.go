// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
)

// latestGenerationCTEQueries is the set of corpus-wide production queries that
// select the latest active generation per scope through backfill.LatestGenerationCTE
// (or its scope-bound DISTINCT ON sibling). Every query here must use DISTINCT ON
// (generation.scope_id) and never re-introduce the #3704 correlated subquery.
var latestGenerationCTEQueries = map[string]string{
	"listLatestRelationshipFactRecordsQuery":                  listLatestRelationshipFactRecordsQuery,
	"backfill.ListDeferredScopedRelationshipFactRecordsQuery": backfill.ListDeferredScopedRelationshipFactRecordsQuery,
	"listScopeGenerationWorkQuery":                            listScopeGenerationWorkQuery,
}

// scopedLatestGenerationLateralQueries is the set of scope-bounded production
// queries rewritten in #11986 to resolve COALESCE(scope.active_generation_id,
// latest_gen.generation_id) via JOIN LATERAL (... ORDER BY generation.ingested_at
// DESC, generation.generation_id DESC LIMIT 1) backed by
// scope_generations_scope_latest_lookup_idx instead of scanning all
// scope_generations rows with an un-scoped DISTINCT ON CTE.
var scopedLatestGenerationLateralQueries = map[string]string{
	"backfill.ActiveRepositoryGenerationsQuery":                                              backfill.ActiveRepositoryGenerationsQuery,
	"backfill.ActiveScopeGenerationPartitionsQuery":                                          backfill.ActiveScopeGenerationPartitionsQuery,
	"backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery":                           backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery,
	"backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery":                  backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
	"backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery":                 backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
	"backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery":       backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
	"backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery":      backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
	"backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery":  backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery,
	"backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery": backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery,
	"backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery":        backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery,
	"backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery":       backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery,
	"resolveRepoActiveGenerationsQuery":                                                      resolveRepoActiveGenerationsQuery,
	"backfill.ListArgoCDGeneratorConfigFactRecordsQuery":                                     backfill.ListArgoCDGeneratorConfigFactRecordsQuery,
	"backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery":                            backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
	"backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery":                           backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	"repositoryFreshnessResolveQuery":                                                        repositoryFreshnessResolveQuery,
	"targeted.CatalogBaselineQuery":                                                          targeted.CatalogBaselineQuery,
}

// TestLatestGenerationCTEHasNoCorrelatedSubquery is the #3704/#11986 regression
// gate. Neither corpus-wide DISTINCT ON queries nor scope-bounded LATERAL
// queries may re-introduce the per-scope correlated subquery
// (`WHERE candidate.scope_id = generation.scope_id`).
func TestLatestGenerationCTEHasNoCorrelatedSubquery(t *testing.T) {
	t.Parallel()

	const correlatedMarker = "WHERE candidate.scope_id = generation.scope_id"
	for name, query := range latestGenerationCTEQueries {
		if strings.Contains(query, correlatedMarker) {
			t.Errorf("%s still embeds the correlated latest-generation subquery (%q); it must use the DISTINCT ON rewrite", name, correlatedMarker)
		}
		if !strings.Contains(query, "DISTINCT ON (generation.scope_id)") {
			t.Errorf("%s must select the latest generation with DISTINCT ON (generation.scope_id)", name)
		}
	}
	for name, query := range scopedLatestGenerationLateralQueries {
		if strings.Contains(query, correlatedMarker) {
			t.Errorf("%s still embeds the correlated latest-generation subquery (%q)", name, correlatedMarker)
		}
		if strings.Contains(query, "DISTINCT ON (generation.scope_id)") {
			t.Errorf("%s must use scope-bounded JOIN LATERAL instead of un-scoped DISTINCT ON (generation.scope_id)", name)
		}
		for _, want := range []string{
			"JOIN LATERAL (",
			"ORDER BY generation.ingested_at DESC, generation.generation_id DESC",
			"LIMIT 1",
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s missing %q for scope-bounded LATERAL latest-generation lookup", name, want)
			}
		}
	}
}

// TestLatestGenerationCTEPreservesActiveGenerationPreference pins the truth-
// preserving COALESCE across both corpus-wide DISTINCT ON queries and
// scope-bounded LATERAL queries: the active scope pointer
// (ingestion_scopes.active_generation_id) always wins over the newest-by-
// ingested-time generation.
func TestLatestGenerationCTEPreservesActiveGenerationPreference(t *testing.T) {
	t.Parallel()

	for name, query := range latestGenerationCTEQueries {
		if !strings.Contains(query, "COALESCE(") || !strings.Contains(query, "scope.active_generation_id") {
			t.Errorf("%s must keep COALESCE(scope.active_generation_id, latest) generation precedence", name)
		}
		if !strings.Contains(query, "ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC") {
			t.Errorf("%s DISTINCT ON must order by (scope_id, ingested_at DESC, generation_id DESC) to pick the newest generation deterministically", name)
		}
	}
	for name, query := range scopedLatestGenerationLateralQueries {
		if !strings.Contains(query, "COALESCE(") || !strings.Contains(query, "scope.active_generation_id") {
			t.Errorf("%s must keep COALESCE(scope.active_generation_id, latest) generation precedence", name)
		}
		if !strings.Contains(query, "ORDER BY generation.ingested_at DESC, generation.generation_id DESC") {
			t.Errorf("%s LATERAL must order by (ingested_at DESC, generation_id DESC) to pick the newest generation deterministically", name)
		}
	}
}

// TestScopeGenerationsLatestLookupIndexExists pins the covering index that backs
// the DISTINCT ON latest-generation sort. The DISTINCT ON orders each scope's
// generations by (ingested_at DESC, generation_id DESC); a leading
// (scope_id, ingested_at DESC, generation_id DESC) index lets Postgres satisfy
// the per-scope ordering without a full sort of scope_generations.
func TestScopeGenerationsLatestLookupIndexExists(t *testing.T) {
	t.Parallel()

	var generations Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "scope_generations" {
			generations = def
			break
		}
	}
	if generations.Name == "" {
		t.Fatal("scope_generations definition missing")
	}
	for _, want := range []string{
		"scope_generations_scope_latest_lookup_idx",
		"(scope_id, ingested_at DESC, generation_id DESC)",
	} {
		if !strings.Contains(generations.SQL, want) {
			t.Fatalf("scope_generations SQL missing %q for the latest-generation DISTINCT ON lookup", want)
		}
	}
}

func TestCheck11986LateralIndexPlan(t *testing.T) {
	t.Parallel()

	validPlan := `
Limit  (cost=0.28..6.19 rows=1 width=24) (actual time=0.002..0.002 rows=1.00 loops=6)
  ->  Index Only Scan using scope_generations_scope_latest_lookup_idx on scope_generations generation  (cost=0.28..12.10 rows=2 width=24) (actual time=0.002..0.002 rows=1.00 loops=6)
        Index Cond: (scope_id = scope.scope_id)
        Heap Fetches: 6
`
	if err := check11986LateralIndexPlan(validPlan); err != nil {
		t.Fatalf("valid LATERAL plan rejected: %v", err)
	}

	unscopedIndexWalk := `
Unique  (cost=0.28..120.00 rows=2000 width=48)
  ->  Index Only Scan using scope_generations_scope_latest_lookup_idx on scope_generations generation  (cost=0.28..100.00 rows=4000 width=48)
        Heap Fetches: 0
  ->  Index Scan using ingestion_scopes_pkey on ingestion_scopes scope  (cost=0.28..8.30 rows=1 width=48)
        Index Cond: (scope_id = generation.scope_id)
`
	if err := check11986LateralIndexPlan(unscopedIndexWalk); err == nil {
		t.Fatal("unscoped index walk without scope_id Index Cond on scope_generations_scope_latest_lookup_idx must fail")
	}

	seqScanPlan := `
Seq Scan on scope_generations generation  (cost=0.00..100.00 rows=4000 width=48)
`
	if err := check11986LateralIndexPlan(seqScanPlan); err == nil {
		t.Fatal("Seq Scan on scope_generations must fail")
	}
}
