// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestChunkDeleteFactsQueryMatchesPrimaryKeyPairs pins the #13647 delete
// shape: fact_records is LIST-partitioned on domain_family with PRIMARY KEY
// (domain_family, fact_id), so a fact_id-only predicate cannot prune
// partitions or seek the leaf primary keys and Seq Scans every leaf once per
// page. The delete must match exact (domain_family, fact_id) pairs from two
// parallel arrays: two independent = ANY arrays would form a cross product
// and could delete a same-id fact of another family.
func TestChunkDeleteFactsQueryMatchesPrimaryKeyPairs(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"DELETE FROM fact_records",
		"(domain_family, fact_id) IN (",
		"SELECT page.domain_family, page.fact_id",
		"unnest($1::text[], $2::text[]) AS page(fact_id, domain_family)",
	} {
		if !strings.Contains(ChunkDeleteFactsQuery, want) {
			t.Errorf("ChunkDeleteFactsQuery lacks %q:\n%s", want, ChunkDeleteFactsQuery)
		}
	}
	for _, forbidden := range []string{"fact_id = ANY(", "domain_family = ANY("} {
		if strings.Contains(ChunkDeleteFactsQuery, forbidden) {
			t.Errorf("ChunkDeleteFactsQuery carries %q: an unpaired array predicate", forbidden)
		}
	}
	if !strings.Contains(ChunkPageQuery, "fact.domain_family") {
		t.Errorf("ChunkPageQuery does not return fact.domain_family, so the delete cannot pair it:\n%s", ChunkPageQuery)
	}
}

// TestChunkPredrainDeletePassesThePagedFamilyPairs drives one over-limit
// predrain page that spans two families and requires the fact delete to bind
// exactly the paged ids as $1 and their own families, index-aligned, as $2.
func TestChunkPredrainDeletePassesThePagedFamilyPairs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	var page [][]any
	var wantIDs, wantFamilies []string
	for i := 0; i < 100; i++ {
		id := "huge-fact-" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26))
		kind, family := "metric", "operations"
		if i%2 == 0 {
			kind, family = "content_entity", "code"
		}
		page = append(page, []any{id, kind, false, "", "", "", family})
		wantIDs = append(wantIDs, id)
		wantFamilies = append(wantFamilies, family)
	}
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{
			{"scope-a", "generation-huge", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), false},
		},
		prescreenRows:    [][]any{{"generation-huge", int64(101)}},
		chunkPageScripts: [][][]any{page, {}},
		execResults: append(
			[]sql.Result{fakeRowsAffected{n: 100}},
			generationRetentionExecResults(1, 0, 0, 0, 0, 0, 0, 0, 0, 0)...,
		),
	}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }

	if _, err := store.PruneSupersededGenerations(context.Background(), GenerationRetentionPolicy{
		MinSupersededGenerations: 1,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "test-revision",
	}); err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	deletes := 0
	for _, exec := range database.execs {
		if !strings.Contains(exec.Query, "retention: over-limit chunk fact delete") {
			continue
		}
		deletes++
		if len(exec.Args) != 2 {
			t.Fatalf("chunk fact delete binds %d args, want 2 (ids, families)", len(exec.Args))
		}
		ids, _ := exec.Args[0].([]string)
		families, _ := exec.Args[1].([]string)
		if !slices.Equal(ids, wantIDs) {
			t.Fatalf("chunk fact delete ids = %v, want the paged ids %v", ids, wantIDs)
		}
		if !slices.Equal(families, wantFamilies) {
			t.Fatalf("chunk fact delete families = %v, want each paged fact's own family %v", families, wantFamilies)
		}
	}
	if deletes != 1 {
		t.Fatalf("chunk fact deletes = %d, want 1", deletes)
	}
}

// TestChunkPruneQueriesUseLateralLimitOneProbes pins #13742: both chunk
// predrain content prunes must probe retained facts with a bounded
// LEFT JOIN LATERAL (... LIMIT 1) instead of NOT EXISTS, and
// ChunkPruneEntitiesQuery must materialize its single-reference doomed CTE.
// Under NOT EXISTS on cold planner stats (or PostgreSQL generic plans), the
// planner pulls up the anti-join into Nested Loop Anti Join + Materialize over
// fact_records_code (15M-18M join-filter rows per 6,000-key page) instead of
// per-key seeks on fact_records_{file,content_entity}_key_idx.
func TestChunkPruneQueriesUseLateralLimitOneProbes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		query string
		wants []string
	}{
		{
			name:  "ChunkPruneFilesQuery",
			query: ChunkPruneFilesQuery,
			wants: []string{
				"LEFT JOIN LATERAL (",
				"SELECT 1 AS found",
				"LIMIT 1",
				") AS live ON TRUE",
				"WHERE live.found IS NULL",
			},
		},
		{
			name:  "ChunkPruneEntitiesQuery",
			query: ChunkPruneEntitiesQuery,
			wants: []string{
				"doomed AS MATERIALIZED (",
				"LEFT JOIN LATERAL (",
				"SELECT 1 AS found",
				"LIMIT 1",
				") AS live ON TRUE",
				"WHERE live.found IS NULL",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.wants {
				if !strings.Contains(tc.query, want) {
					t.Errorf("%s lacks %q:\n%s", tc.name, want, tc.query)
				}
			}
			if strings.Contains(tc.query, "WHERE NOT EXISTS (") {
				t.Errorf("%s still carries WHERE NOT EXISTS ( vulnerable to cold-stats Nested Loop Anti Join:\n%s", tc.name, tc.query)
			}
		})
	}
}
