// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestGenerationRetentionSchemaStoresOnlySafeIdentifiers(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS generation_retention_events",
		"event_id TEXT PRIMARY KEY",
		"scope_id_hash TEXT NOT NULL",
		"generation_id_hash TEXT NOT NULL",
		"policy_scope TEXT NOT NULL",
		"policy_revision TEXT NOT NULL",
		"row_counts JSONB NOT NULL DEFAULT '{}'::jsonb",
		"generation_retention_events_scope_idx",
	} {
		if !strings.Contains(generationRetentionEventSchemaSQL, want) {
			t.Fatalf("generation retention schema missing %q:\n%s", want, generationRetentionEventSchemaSQL)
		}
	}
	for _, forbidden := range []string{"scope_id TEXT", "generation_id TEXT", "source_key", "source_name", "repository", "raw"} {
		if strings.Contains(generationRetentionEventSchemaSQL, forbidden) {
			t.Fatalf("generation retention schema stores forbidden field %q:\n%s", forbidden, generationRetentionEventSchemaSQL)
		}
	}
	if !strings.Contains(insertGenerationRetentionEventQuery, "ON CONFLICT (event_id) DO NOTHING") {
		t.Fatalf("generation retention insert is not idempotent:\n%s", insertGenerationRetentionEventQuery)
	}
}

func TestGenerationRetentionCandidateQueryProtectsWindowAndLocks(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"ROW_NUMBER() OVER (PARTITION BY generation.scope_id",
		"generation.status = 'superseded'",
		"ranked.superseded_at < $1",
		"superseded_rank > $2",
		"scope.active_generation_id",
		"status IN ('claimed', 'running', 'retrying')",
		"FOR UPDATE",
		"SKIP LOCKED",
		"LIMIT $3",
		"live_work AS MATERIALIZED",
		"eligible_scopes",
	} {
		if !strings.Contains(generationRetentionCandidateQuery, want) {
			t.Fatalf("candidate query missing %q:\n%s", want, generationRetentionCandidateQuery)
		}
	}
}

func TestGenerationRetentionRowCountsAreGenerationAware(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"SELECT candidate.generation_id, 'fact_records'",
		"GROUP BY candidate.generation_id",
		"SELECT candidate.generation_id, 'shared_projection_intents'",
		"SELECT candidate.generation_id, 'content_file_references'",
		"SELECT candidate.generation_id, 'content_entities'",
		"SELECT candidate.generation_id, 'content_files'",
		// #7396: the cascade children count arms (partitioned terms
		// table and one small child shown; the migrated-schema live
		// test pins every arm with exact counts).
		"SELECT candidate.generation_id, 'eshu_search_index_terms'",
		"LEFT JOIN eshu_search_index_terms AS row",
		"SELECT candidate.generation_id, 'activation_obligations'",
		"SELECT candidate.generation_id, 'producer_activation_obligations'",
		// #9376: the claim-plane commit fence rows, generation-keyed.
		"SELECT candidate.generation_id, 'generation_commit_fences'",
		"LEFT JOIN generation_commit_fences AS row\n  ON row.generation_id = candidate.generation_id",
		// #10512: both package key arms count directly on
		// (scope_id, generation_id), the delete envelope, with no
		// fact-join scalar subquery.
		"LEFT JOIN package_manifest_consumption_keys AS keys\n  ON keys.scope_id = generation.scope_id\n AND keys.generation_id = candidate.generation_id",
		"LEFT JOIN package_registry_identity_keys AS keys\n  ON keys.scope_id = generation.scope_id\n AND keys.generation_id = candidate.generation_id",
		// #10875: the security-alert reconciliation arm counts on the
		// same envelope, so its pre-count charges the orphan keys its
		// delete removes.
		"SELECT candidate.generation_id, 'security_alert_reconciliation_keys'",
		"LEFT JOIN security_alert_reconciliation_keys AS keys\n  ON keys.scope_id = generation.scope_id\n AND keys.generation_id = candidate.generation_id",
		// #10878: the reopen fingerprint/epoch arms cascade through
		// fact_work_items by work_item_id like the #8300 arm.
		"SELECT candidate.generation_id, 'aws_drift_reopen_fingerprints'",
		"LEFT JOIN aws_drift_reopen_fingerprints AS fp\n  ON fp.work_item_id = work.work_item_id",
		"SELECT candidate.generation_id, 'container_identity_reopen_epochs'",
		"LEFT JOIN container_identity_reopen_epochs AS fp\n  ON fp.work_item_id = work.work_item_id",
		// #10877: the corpus-narrow reopen fingerprint arms (migration 321),
		// same cascade shape as the #8300 arm.
		"SELECT candidate.generation_id, 'workload_materialization_reopen_fingerprints'",
		"LEFT JOIN workload_materialization_reopen_fingerprints AS fp\n  ON fp.work_item_id = work.work_item_id",
		"SELECT candidate.generation_id, 'service_catalog_correlation_reopen_fingerprints'",
		"LEFT JOIN service_catalog_correlation_reopen_fingerprints AS fp\n  ON fp.work_item_id = work.work_item_id",
		// #12225: Terraform provider and module declaration catalog arms
		// (migration 452), generation-keyed on their *_generation_idx indexes.
		"SELECT candidate.generation_id, 'terraform_provider_declarations'",
		"LEFT JOIN terraform_provider_declarations AS row\n  ON row.generation_id = candidate.generation_id",
		"SELECT candidate.generation_id, 'terraform_module_declarations'",
		"LEFT JOIN terraform_module_declarations AS row\n  ON row.generation_id = candidate.generation_id",
	} {
		if !strings.Contains(generationRetentionRowCountsQuery, want) {
			t.Fatalf("row-count query missing %q:\n%s", want, generationRetentionRowCountsQuery)
		}
	}
	if strings.Contains(generationRetentionRowCountsQuery, "JOIN package_manifest_consumption_keys AS keys\n     ON keys.fact_id = fact.fact_id") ||
		strings.Contains(generationRetentionRowCountsQuery, "JOIN package_registry_identity_keys AS keys\n     ON keys.fact_id = fact.fact_id") {
		t.Fatalf("row-count query still counts package keys through facts:\n%s", generationRetentionRowCountsQuery)
	}
}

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
			fakeResult{},           // retention event insert
			fakeRowsAffected{n: 2}, // shared_projection_intents delete
			fakeRowsAffected{n: 0}, // shared_projection_unroutable_intents delete
			fakeRowsAffected{n: 0}, // content_file_references prune
			fakeResult{},           // infra inventory repository locks
			fakeRowsAffected{n: 0}, // content_entities prune
			fakeRowsAffected{n: 0}, // infra_resource_entities orphan delete
			fakeRowsAffected{n: 0}, // content_files prune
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
	if len(database.execs) != 10 {
		t.Fatalf("exec count = %d, want 10", len(database.execs))
	}
	pruneAt := -1
	for i, call := range database.execs {
		if strings.Contains(call.query, "DELETE FROM content_entities") {
			pruneAt = i
		}
	}
	if pruneAt < 1 || pruneAt+1 >= len(database.execs) {
		t.Fatalf("content_entities prune at %d, want it bracketed by the infra inventory statements", pruneAt)
	}
	if !strings.Contains(database.execs[pruneAt-1].query, "pg_advisory_xact_lock") {
		t.Fatalf("exec before content_entities prune = %q, want the infra inventory repository locks", database.execs[pruneAt-1].query)
	}
	if !strings.Contains(database.execs[pruneAt+1].query, "DELETE FROM infra_resource_entities") {
		t.Fatalf("exec after content_entities prune = %q, want the infra inventory orphan delete", database.execs[pruneAt+1].query)
	}
	if got, want := result.RowsPruned["infra_resource_entities"], int64(0); got != want {
		t.Fatalf("infra_resource_entities pruned = %d, want %d", got, want)
	}
	if _, reported := result.RowsPruned["infra_resource_entities"]; !reported {
		t.Fatal("RowsPruned must report infra_resource_entities")
	}
	if !strings.Contains(database.execs[0].query, "INSERT INTO generation_retention_events") {
		t.Fatalf("first exec = %q, want retention event before deletion", database.execs[0].query)
	}
	last := database.execs[len(database.execs)-1]
	if !strings.Contains(last.query, "DELETE FROM scope_generations") {
		t.Fatalf("last exec = %q, want scope_generations delete last", last.query)
	}
	for _, call := range database.execs {
		for _, arg := range call.args {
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
			fakeResult{},           // retention event insert for generation-small
			fakeRowsAffected{n: 0}, // shared_projection_intents delete
			fakeRowsAffected{n: 0}, // shared_projection_unroutable_intents delete
			fakeRowsAffected{n: 0}, // content_file_references prune
			fakeResult{},           // infra inventory repository locks
			fakeRowsAffected{n: 0}, // content_entities prune
			fakeRowsAffected{n: 0}, // infra_resource_entities orphan delete
			fakeRowsAffected{n: 0}, // content_files prune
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
	if len(database.execs) != 10 {
		t.Fatalf("exec count = %d, want 10", len(database.execs))
	}
	pruneAt := -1
	for i, call := range database.execs {
		if strings.Contains(call.query, "DELETE FROM content_entities") {
			pruneAt = i
		}
	}
	if pruneAt < 1 || pruneAt+1 >= len(database.execs) {
		t.Fatalf("content_entities prune at %d, want it bracketed by the infra inventory statements", pruneAt)
	}
	if !strings.Contains(database.execs[pruneAt-1].query, "pg_advisory_xact_lock") {
		t.Fatalf("exec before content_entities prune = %q, want the infra inventory repository locks", database.execs[pruneAt-1].query)
	}
	if !strings.Contains(database.execs[pruneAt+1].query, "DELETE FROM infra_resource_entities") {
		t.Fatalf("exec after content_entities prune = %q, want the infra inventory orphan delete", database.execs[pruneAt+1].query)
	}
	if got, want := result.RowsPruned["infra_resource_entities"], int64(0); got != want {
		t.Fatalf("infra_resource_entities pruned = %d, want %d", got, want)
	}
	if _, reported := result.RowsPruned["infra_resource_entities"]; !reported {
		t.Fatal("RowsPruned must report infra_resource_entities")
	}
	deleteIDs, ok := database.execs[1].args[0].([]string)
	if !ok {
		t.Fatalf("delete ids arg type = %T, want []string", database.execs[1].args[0])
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
