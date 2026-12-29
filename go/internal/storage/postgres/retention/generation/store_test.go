// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestGenerationRetentionStorePrunesEligibleGenerationBatch(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{{
			"scope-old",
			"generation-old",
			"repository",
			now.Add(-10 * 24 * time.Hour),
			now.Add(-11 * 24 * time.Hour),
			false,
		}},
		countRows: [][]any{
			{"generation-old", "fact_records", int64(3)},
			{"generation-old", "fact_work_items", int64(1)},
			{"generation-old", "shared_projection_intents", int64(2)},
		},
		execResults: []sql.Result{
			fake.Result{},          // retention event insert
			fakeRowsAffected{n: 2}, // shared_projection_intents delete
			fakeRowsAffected{n: 0}, // shared_projection_unroutable_intents delete
			fakeRowsAffected{n: 7}, // terraform_provider_declarations delete
			fakeRowsAffected{n: 5}, // terraform_module_declarations delete
			fakeRowsAffected{n: 0}, // content_file_references prune
			fake.Result{},          // infra inventory repository locks
			fakeRowsAffected{n: 0}, // content_entities prune
			fakeRowsAffected{n: 0}, // infra_resource_entities orphan delete
			fakeRowsAffected{n: 0}, // content_files prune
			fake.Result{},          // fact_work_items pre-delete lock
			fakeRowsAffected{n: 1}, // scope_generations delete cascades owned rows
		},
	}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }

	result, err := store.PruneSupersededGenerations(context.Background(), GenerationRetentionPolicy{
		MinSupersededGenerations: 1,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "test-revision",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 1 {
		t.Fatalf("GenerationsPruned = %d, want 1", result.GenerationsPruned)
	}
	if got, want := result.RowsPruned["fact_records"], int64(3); got != want {
		t.Fatalf("fact_records pruned = %d, want %d", got, want)
	}
	if got, want := result.RowsPruned["shared_projection_intents"], int64(2); got != want {
		t.Fatalf("shared_projection_intents pruned = %d, want %d", got, want)
	}
	// 7 since #5984 added the shared_projection_unroutable_intents reap. That
	// table carries no foreign keys on purpose (an empty scope_id would make an
	// FK reject the insert that records a loss), so it does not cascade and
	// needs its own delete or the rows outlive their generation.
	// 9 since #6793: the infra_resource_entities read model takes the
	// per-repository derive locks before the content_entities prune and drops
	// its orphaned rows right after it, in the same transaction.
	// 10 since #8261: the pruned generations' work rows are locked in
	// work_item_id COLLATE "C" order before the scope_generations delete.
	// 12 since #12225: explicit indexed deletes for
	// terraform_provider_declarations and terraform_module_declarations.
	if len(database.execs) != 12 {
		t.Fatalf("exec count = %d, want 12", len(database.execs))
	}
	if got, want := result.RowsPruned["terraform_provider_declarations"], int64(7); got != want {
		t.Fatalf("terraform_provider_declarations pruned = %d, want %d", got, want)
	}
	if got, want := result.RowsPruned["terraform_module_declarations"], int64(5); got != want {
		t.Fatalf("terraform_module_declarations pruned = %d, want %d", got, want)
	}
	providerDeleteAt, moduleDeleteAt, workLockAt, generationsDeleteAt := -1, -1, -1, -1
	for i, call := range database.execs {
		switch {
		case strings.Contains(call.Query, "DELETE FROM terraform_provider_declarations"):
			providerDeleteAt = i
			if !strings.Contains(call.Query, "WHERE generation_id = ANY($1::text[])") {
				t.Fatalf("provider delete missing generation_id ANY predicate:\n%s", call.Query)
			}
		case strings.Contains(call.Query, "DELETE FROM terraform_module_declarations"):
			moduleDeleteAt = i
			if !strings.Contains(call.Query, "WHERE generation_id = ANY($1::text[])") {
				t.Fatalf("module delete missing generation_id ANY predicate:\n%s", call.Query)
			}
		case call.Query == LockPrunedGenerationWorkItemsQuery:
			workLockAt = i
		case strings.Contains(call.Query, "DELETE FROM scope_generations"):
			generationsDeleteAt = i
		}
	}
	if providerDeleteAt < 0 || moduleDeleteAt < 0 || workLockAt < 0 || generationsDeleteAt < 0 {
		t.Fatalf("missing expected deletes/locks: provider=%d module=%d workLock=%d generations=%d",
			providerDeleteAt, moduleDeleteAt, workLockAt, generationsDeleteAt)
	}
	if providerDeleteAt >= workLockAt || providerDeleteAt >= generationsDeleteAt {
		t.Fatalf("terraform_provider_declarations delete at %d, want before work lock (%d) and scope_generations (%d)",
			providerDeleteAt, workLockAt, generationsDeleteAt)
	}
	if moduleDeleteAt >= workLockAt || moduleDeleteAt >= generationsDeleteAt {
		t.Fatalf("terraform_module_declarations delete at %d, want before work lock (%d) and scope_generations (%d)",
			moduleDeleteAt, workLockAt, generationsDeleteAt)
	}
	pruneAt := -1
	for i, call := range database.execs {
		if strings.Contains(call.Query, "DELETE FROM content_entities") {
			pruneAt = i
		}
	}
	if pruneAt < 1 || pruneAt+1 >= len(database.execs) {
		t.Fatalf("content_entities prune at %d, want it bracketed by the infra inventory statements", pruneAt)
	}
	if !strings.Contains(database.execs[pruneAt-1].Query, "pg_advisory_xact_lock") {
		t.Fatalf("exec before content_entities prune = %q, want the infra inventory repository locks", database.execs[pruneAt-1].Query)
	}
	if !strings.Contains(database.execs[pruneAt+1].Query, "DELETE FROM infra_resource_entities") {
		t.Fatalf("exec after content_entities prune = %q, want the infra inventory orphan delete", database.execs[pruneAt+1].Query)
	}
	if got, want := result.RowsPruned["infra_resource_entities"], int64(0); got != want {
		t.Fatalf("infra_resource_entities pruned = %d, want %d", got, want)
	}
	if _, reported := result.RowsPruned["infra_resource_entities"]; !reported {
		t.Fatal("RowsPruned must report infra_resource_entities")
	}
	if !strings.Contains(database.execs[0].Query, "INSERT INTO generation_retention_events") {
		t.Fatalf("first exec = %q, want retention event before deletion", database.execs[0].Query)
	}
	last := database.execs[len(database.execs)-1]
	if !strings.Contains(last.Query, "DELETE FROM scope_generations") {
		t.Fatalf("last exec = %q, want scope_generations delete last", last.Query)
	}
	for _, call := range database.execs {
		for _, arg := range call.Args {
			if text, ok := arg.(string); ok {
				if strings.Contains(text, "scope-old") || strings.Contains(text, "generation-old") {
					t.Fatalf("retention write leaked raw scope/generation identifier in arg %q", text)
				}
			}
		}
	}
}

func TestGenerationRetentionStoreRowLimitSkipDoesNotReportRowsPruned(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{{
			"scope-old",
			"generation-old",
			"repository",
			now.Add(-10 * 24 * time.Hour),
			now.Add(-11 * 24 * time.Hour),
			false,
		}},
		countRows: [][]any{
			{"generation-old", "fact_records", int64(101)},
			{"generation-old", "fact_work_items", int64(1)},
		},
	}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }

	result, err := store.PruneSupersededGenerations(context.Background(), GenerationRetentionPolicy{
		MinSupersededGenerations: 1,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "test-revision",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 0 {
		t.Fatalf("GenerationsPruned = %d, want 0", result.GenerationsPruned)
	}
	// 101 own fact rows over a limit of 100 at count time, after a clean
	// pre-screen: #7334 fix 3 reports row_limit_own_rows, not row_limit.
	// Since #7981 this is the facts-grew race; the next cycle chunks it.
	if got, want := result.Skipped["row_limit_own_rows"], 1; got != want {
		t.Fatalf("Skipped[row_limit_own_rows] = %d, want %d", got, want)
	}
	if len(result.RowsPruned) != 0 {
		t.Fatalf("RowsPruned = %#v, want empty for skipped batch", result.RowsPruned)
	}
	if len(database.execs) != 0 {
		t.Fatalf("exec count = %d, want 0 for skipped batch", len(database.execs))
	}
}

func TestGenerationRetentionStoreRowLimitSkipDoesNotBlockLaterCandidate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{
			{
				"scope-huge",
				"generation-huge",
				"repository",
				now.Add(-12 * 24 * time.Hour),
				now.Add(-13 * 24 * time.Hour),
				false,
			},
			{
				"scope-small",
				"generation-small",
				"repository",
				now.Add(-11 * 24 * time.Hour),
				now.Add(-12 * 24 * time.Hour),
				false,
			},
		},
		countRows: [][]any{
			{"generation-huge", "fact_records", int64(101)},
			{"generation-small", "fact_records", int64(2)},
			{"generation-small", "fact_work_items", int64(1)},
		},
		execResults: []sql.Result{
			fake.Result{},          // retention event insert for generation-small
			fakeRowsAffected{n: 0}, // shared_projection_intents delete
			fakeRowsAffected{n: 0}, // shared_projection_unroutable_intents delete
			fakeRowsAffected{n: 0}, // terraform_provider_declarations delete
			fakeRowsAffected{n: 0}, // terraform_module_declarations delete
			fakeRowsAffected{n: 0}, // content_file_references prune
			fake.Result{},          // infra inventory repository locks
			fakeRowsAffected{n: 0}, // content_entities prune
			fakeRowsAffected{n: 0}, // infra_resource_entities orphan delete
			fakeRowsAffected{n: 0}, // content_files prune
			fake.Result{},          // fact_work_items pre-delete lock
			fakeRowsAffected{n: 1}, // scope_generations delete
		},
	}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }

	result, err := store.PruneSupersededGenerations(context.Background(), GenerationRetentionPolicy{
		MinSupersededGenerations: 1,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "test-revision",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	// generation-huge is over on own facts alone, so #7334 fix 3 reports
	// row_limit_own_rows; generation-small still prunes behind it.
	if got, want := result.Skipped["row_limit_own_rows"], 1; got != want {
		t.Fatalf("Skipped[row_limit_own_rows] = %d, want %d", got, want)
	}
	if got, want := result.GenerationsPruned, 1; got != want {
		t.Fatalf("GenerationsPruned = %d, want %d", got, want)
	}
	if got, want := result.RowsPruned["fact_records"], int64(2); got != want {
		t.Fatalf("fact_records pruned = %d, want %d", got, want)
	}
	// 7 since #5984 added the shared_projection_unroutable_intents reap. That
	// table carries no foreign keys on purpose (an empty scope_id would make an
	// FK reject the insert that records a loss), so it does not cascade and
	// needs its own delete or the rows outlive their generation.
	// 9 since #6793: the infra_resource_entities read model takes the
	// per-repository derive locks before the content_entities prune and drops
	// its orphaned rows right after it, in the same transaction.
	// 10 since #8261: the pruned generations' work rows are locked in
	// work_item_id COLLATE "C" order before the scope_generations delete.
	// 12 since #12225: explicit indexed deletes for
	// terraform_provider_declarations and terraform_module_declarations.
	if len(database.execs) != 12 {
		t.Fatalf("exec count = %d, want 12", len(database.execs))
	}
	pruneAt := -1
	for i, call := range database.execs {
		if strings.Contains(call.Query, "DELETE FROM content_entities") {
			pruneAt = i
		}
	}
	if pruneAt < 1 || pruneAt+1 >= len(database.execs) {
		t.Fatalf("content_entities prune at %d, want it bracketed by the infra inventory statements", pruneAt)
	}
	if !strings.Contains(database.execs[pruneAt-1].Query, "pg_advisory_xact_lock") {
		t.Fatalf("exec before content_entities prune = %q, want the infra inventory repository locks", database.execs[pruneAt-1].Query)
	}
	if !strings.Contains(database.execs[pruneAt+1].Query, "DELETE FROM infra_resource_entities") {
		t.Fatalf("exec after content_entities prune = %q, want the infra inventory orphan delete", database.execs[pruneAt+1].Query)
	}
	if got, want := result.RowsPruned["infra_resource_entities"], int64(0); got != want {
		t.Fatalf("infra_resource_entities pruned = %d, want %d", got, want)
	}
	if _, reported := result.RowsPruned["infra_resource_entities"]; !reported {
		t.Fatal("RowsPruned must report infra_resource_entities")
	}
	deleteIDs, ok := database.execs[1].Args[0].([]string)
	if !ok {
		t.Fatalf("delete ids arg type = %T, want []string", database.execs[1].Args[0])
	}
	if len(deleteIDs) != 1 || deleteIDs[0] != "generation-small" {
		t.Fatalf("delete ids = %#v, want only generation-small", deleteIDs)
	}
}

func TestGenerationRetentionStoreRowLimitCountsContentCleanupRows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{{
			"scope-content",
			"generation-content",
			"repository",
			now.Add(-10 * 24 * time.Hour),
			now.Add(-11 * 24 * time.Hour),
			false,
		}},
		countRows: [][]any{
			{"generation-content", "fact_records", int64(1)},
			{"generation-content", "content_file_references", int64(101)},
		},
	}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }

	result, err := store.PruneSupersededGenerations(context.Background(), GenerationRetentionPolicy{
		MinSupersededGenerations: 1,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "test-revision",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	// 101 content rows outside the ledger over a limit of 100: #7334 fix 3
	// reports row_limit_own_rows, not row_limit.
	if got, want := result.Skipped["row_limit_own_rows"], 1; got != want {
		t.Fatalf("Skipped[row_limit_own_rows] = %d, want %d", got, want)
	}
	if len(result.RowsPruned) != 0 {
		t.Fatalf("RowsPruned = %#v, want empty for content-row skip", result.RowsPruned)
	}
	if len(database.execs) != 0 {
		t.Fatalf("exec count = %d, want 0 for skipped content-heavy batch", len(database.execs))
	}
}

// TestGenerationRetentionContentPruneQueriesInvalidateCoverageSummaries pins
// #12420: both the direct retention prunes and the chunk-predrain prunes for
// content_files and content_entities invalidate affected rows in
// repository_content_coverage_summaries inside the same statement.
func TestGenerationRetentionContentPruneQueriesInvalidateCoverageSummaries(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"prune_content_entities", PruneContentEntitiesForGenerationsQuery},
		{"prune_content_files", PruneContentFilesForGenerationsQuery},
		{"chunk_prune_files", ChunkPruneFilesQuery},
		{"chunk_prune_entities", ChunkPruneEntitiesQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(tc.query, "DELETE FROM repository_content_coverage_summaries") {
				t.Fatalf("%s missing DELETE FROM repository_content_coverage_summaries invalidation CTE", tc.name)
			}
		})
	}
}
