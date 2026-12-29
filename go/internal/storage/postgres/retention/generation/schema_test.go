// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

func TestGenerationRetentionSchemaStoresOnlySafeIdentifiers(t *testing.T) {
	t.Parallel()

	schemaSQL := generation.GenerationRetentionEventSchemaSQL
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
		if !strings.Contains(schemaSQL, want) {
			t.Fatalf("generation retention schema missing %q:\n%s", want, schemaSQL)
		}
	}
	for _, forbidden := range []string{"scope_id TEXT", "generation_id TEXT", "source_key", "source_name", "repository", "raw"} {
		if strings.Contains(schemaSQL, forbidden) {
			t.Fatalf("generation retention schema stores forbidden field %q:\n%s", forbidden, schemaSQL)
		}
	}
	if !strings.Contains(generation.InsertGenerationRetentionEventQuery, "ON CONFLICT (event_id) DO NOTHING") {
		t.Fatalf("generation retention insert is not idempotent:\n%s", generation.InsertGenerationRetentionEventQuery)
	}
}

func TestGenerationRetentionCandidateQueryProtectsWindowAndLocks(t *testing.T) {
	t.Parallel()

	candidateQuery := statements.CandidateQuery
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
		if !strings.Contains(candidateQuery, want) {
			t.Fatalf("candidate query missing %q:\n%s", want, candidateQuery)
		}
	}
}

func TestGenerationRetentionRowCountsAreGenerationAware(t *testing.T) {
	t.Parallel()

	rowCountsQuery := generation.RowCountsQuery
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
	} {
		if !strings.Contains(rowCountsQuery, want) {
			t.Fatalf("row-count query missing %q:\n%s", want, rowCountsQuery)
		}
	}
	if strings.Contains(generation.RowCountsQuery, "JOIN package_manifest_consumption_keys AS keys\n     ON keys.fact_id = fact.fact_id") ||
		strings.Contains(generation.RowCountsQuery, "JOIN package_registry_identity_keys AS keys\n     ON keys.fact_id = fact.fact_id") {
		t.Fatalf("row-count query still counts package keys through facts:\n%s", generation.RowCountsQuery)
	}
}
