// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cache_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
)

const sampleFullRowCountsQuery = `
WITH generation_retention_row_counts AS (
    SELECT candidate.generation_id, candidate.rank
    FROM unnest($1::text[]) WITH ORDINALITY AS candidate(generation_id, rank)
),
candidate_files AS (
    SELECT 'r' AS repo_id, 'p' AS relative_path, 1 AS attributed_rank
),
doomed_files AS (
    SELECT repo_id, relative_path, attributed_rank FROM candidate_files
),
candidate_entities AS (
    SELECT 'r' AS repo_id, 'e' AS entity_id, 1 AS attributed_rank
),
doomed_entities AS (
    SELECT repo_id, entity_id, attributed_rank FROM candidate_entities
)
SELECT candidate.generation_id, 'fact_records' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'fact_work_items' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'fact_work_item_leases' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'fact_replay_events' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'semantic_extraction_jobs' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'shared_projection_acceptance' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'graph_projection_phase_state' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'graph_projection_phase_repair_queue' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'shared_projection_intents' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'shared_projection_unroutable_intents' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'activation_obligations' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'producer_activation_obligations' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'package_manifest_consumption_keys' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'package_registry_identity_keys' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'deployable_unit_reopen_fingerprints' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'aws_drift_reopen_fingerprints' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'container_identity_reopen_epochs' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'workload_materialization_reopen_fingerprints' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'service_catalog_correlation_reopen_fingerprints' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'deferred_maintenance_reopen_owed' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'argocd_manifest_scope_index' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'terraform_provider_declarations' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'terraform_module_declarations' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'content_file_references' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'content_entities' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'infra_resource_entities' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'content_files' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
UNION ALL
SELECT candidate.generation_id, 'content_file_secret_lines' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate
`

func TestNewQueriesSplitsOwnedVolatileAndDoomedArms(t *testing.T) {
	t.Parallel()

	q := cache.NewQueries(sampleFullRowCountsQuery)
	wantOwned := []string{
		"fact_records",
		"semantic_extraction_jobs",
	}
	if !slices.Equal(q.OwnedTables, wantOwned) {
		t.Fatalf("OwnedTables = %v, want %v", q.OwnedTables, wantOwned)
	}
	if len(q.VolatileTables) != len(cache.VolatileTables()) {
		t.Fatalf("VolatileTables len = %d, want %d", len(q.VolatileTables), len(cache.VolatileTables()))
	}
	if q.SchemaVersion < 2 {
		t.Fatalf("SchemaVersion = %d, want >= 2", q.SchemaVersion)
	}
	for _, forbidden := range []string{
		"doomed_files",
		"doomed_entities",
		"content_files",
		"content_entities",
		"'fact_work_items'",
		"'activation_obligations'",
		"'package_manifest_consumption_keys'",
	} {
		if strings.Contains(q.OwnedQuery, forbidden) {
			t.Fatalf("OwnedQuery unexpectedly contains %q:\n%s", forbidden, q.OwnedQuery)
		}
	}
	for _, want := range []string{
		"'fact_work_items'",
		"'fact_work_item_leases'",
		"'activation_obligations'",
		"'producer_activation_obligations'",
		"'deferred_maintenance_reopen_owed'",
		"'terraform_provider_declarations'",
		"'terraform_module_declarations'",
	} {
		if !strings.Contains(q.VolatileQuery, want) {
			t.Fatalf("VolatileQuery missing %q:\n%s", want, q.VolatileQuery)
		}
	}
	for _, forbidden := range []string{"'fact_records'", "doomed_files", "doomed_entities"} {
		if strings.Contains(q.VolatileQuery, forbidden) {
			t.Fatalf("VolatileQuery unexpectedly contains %q:\n%s", forbidden, q.VolatileQuery)
		}
	}
	for _, want := range []string{"doomed_files", "'content_files'", "'content_file_references'", "'content_file_secret_lines'"} {
		if !strings.Contains(q.DoomedFilesQuery, want) {
			t.Fatalf("DoomedFilesQuery missing %q:\n%s", want, q.DoomedFilesQuery)
		}
	}
	for _, want := range []string{"doomed_entities", "'content_entities'", "'infra_resource_entities'"} {
		if !strings.Contains(q.DoomedEntitiesQuery, want) {
			t.Fatalf("DoomedEntitiesQuery missing %q:\n%s", want, q.DoomedEntitiesQuery)
		}
	}
	if strings.Contains(q.DoomedFilesQuery, "doomed_entities") {
		t.Fatalf("DoomedFilesQuery must not include doomed_entities CTE:\n%s", q.DoomedFilesQuery)
	}
	if strings.Contains(q.DoomedEntitiesQuery, "doomed_files") {
		t.Fatalf("DoomedEntitiesQuery must not include doomed_files CTE:\n%s", q.DoomedEntitiesQuery)
	}
}

func TestDeriveQueriesSchemaVersionChangesWhenOwnedArmsChange(t *testing.T) {
	t.Parallel()

	q1, err := cache.DeriveQueries(sampleFullRowCountsQuery)
	if err != nil {
		t.Fatalf("DeriveQueries(base) error = %v", err)
	}
	extraArm := sampleFullRowCountsQuery + "\nUNION ALL\nSELECT candidate.generation_id, 'iac_reachability_rows' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate\n"
	q2, err := cache.DeriveQueries(extraArm)
	if err != nil {
		t.Fatalf("DeriveQueries(extra) error = %v", err)
	}
	if q1.SchemaVersion == q2.SchemaVersion {
		t.Fatalf("SchemaVersion unchanged (%d) after adding an owned arm", q1.SchemaVersion)
	}
}

func TestDeriveQueriesFailsClosedOnMalformedAndDuplicateArms(t *testing.T) {
	t.Parallel()

	t.Run("merged arms with inline UNION ALL", func(t *testing.T) {
		t.Parallel()
		malformed := strings.Replace(
			sampleFullRowCountsQuery,
			"\nUNION ALL\nSELECT candidate.generation_id, 'semantic_extraction_jobs'",
			" UNION ALL SELECT candidate.generation_id, 'semantic_extraction_jobs'",
			1,
		)
		if _, err := cache.DeriveQueries(malformed); err == nil {
			t.Fatal("DeriveQueries() succeeded on merged arms with two table_name literals, want error")
		}
	})

	t.Run("duplicate table_name arm", func(t *testing.T) {
		t.Parallel()
		dup := sampleFullRowCountsQuery + "\nUNION ALL\nSELECT candidate.generation_id, 'fact_records' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate\n"
		if _, err := cache.DeriveQueries(dup); err == nil {
			t.Fatal("DeriveQueries() succeeded on duplicate table_name arm, want error")
		}
	})

	t.Run("missing volatile arm", func(t *testing.T) {
		t.Parallel()
		missing := strings.Replace(
			sampleFullRowCountsQuery,
			"\nUNION ALL\nSELECT candidate.generation_id, 'activation_obligations' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate",
			"",
			1,
		)
		if _, err := cache.DeriveQueries(missing); err == nil {
			t.Fatal("DeriveQueries() succeeded when volatile table arm was removed, want error")
		}
	})

	t.Run("unclassified future arm fails closed", func(t *testing.T) {
		t.Parallel()
		unknown := sampleFullRowCountsQuery + "\nUNION ALL\nSELECT candidate.generation_id, 'future_unclassified_table' AS table_name, 0::bigint AS row_count FROM generation_retention_row_counts AS candidate\n"
		if _, err := cache.DeriveQueries(unknown); err == nil {
			t.Fatal("DeriveQueries() succeeded on unclassified table arm, want error")
		}
	})
}
