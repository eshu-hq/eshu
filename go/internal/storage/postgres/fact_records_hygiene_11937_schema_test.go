// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

// retired11937FactRecordIndexes lists the nine verified zero-scan fact_records
// indexes retired concurrently in migrations 391-399 (#11937 Part 1A).
var retired11937FactRecordIndexes = []struct {
	indexName     string
	migrationName string
}{
	{"fact_records_active_container_image_refs_idx", "drop_fact_records_active_container_image_refs_idx"},
	{"fact_records_supply_chain_impact_lookup_idx", "drop_fact_records_supply_chain_impact_lookup_idx"},
	{"fact_records_supply_chain_impact_status_lookup_idx", "drop_fact_records_supply_chain_impact_status_lookup_idx"},
	{"fact_records_supply_chain_impact_priority_lookup_idx", "drop_fact_records_supply_chain_impact_priority_lookup_idx"},
	{"fact_records_supply_chain_impact_repository_lookup_idx", "drop_fact_records_supply_chain_impact_repository_lookup_idx"},
	{"fact_records_supply_chain_impact_finding_id_idx", "drop_fact_records_supply_chain_impact_finding_id_idx"},
	{"fact_records_supply_chain_impact_advisory_lookup_idx", "drop_fact_records_supply_chain_impact_advisory_lookup_idx"},
	{"fact_records_supply_chain_impact_group_members_idx", "drop_fact_records_supply_chain_impact_group_members_idx"},
	{"fact_records_sci_foreign_member_tokens_v4_idx", "drop_fact_records_sci_foreign_member_tokens_v4_idx"},
}

// retired11937Part1BFactRecordIndexes lists the six verified zero-scan
// fact_records indexes retired concurrently in migrations 435-440 (#11937 Part 1B).
// catalogName holds the PostgreSQL 63-byte NAMEDATALEN-1 catalog name stored in
// pg_indexes / pg_class (438's 66-byte DDL name truncates to 63 bytes).
var retired11937Part1BFactRecordIndexes = []struct {
	indexName     string
	catalogName   string
	migrationName string
}{
	{
		indexName:     "fact_records_active_package_dependency_entity_idx",
		catalogName:   "fact_records_active_package_dependency_entity_idx",
		migrationName: "drop_fact_records_active_package_dependency_entity_idx",
	},
	{
		indexName:     "fact_records_work_item_external_link_url_idx",
		catalogName:   "fact_records_work_item_external_link_url_idx",
		migrationName: "drop_fact_records_work_item_external_link_url_idx",
	},
	{
		indexName:     "fact_records_container_image_identity_service_anchor_idx",
		catalogName:   "fact_records_container_image_identity_service_anchor_idx",
		migrationName: "drop_fact_records_container_image_identity_service_anchor_idx",
	},
	{
		indexName:     "fact_records_container_image_identity_source_repository_anchor_idx",
		catalogName:   "fact_records_container_image_identity_source_repository_anchor_",
		migrationName: "drop_fact_records_container_image_identity_source_repository_anchor_idx",
	},
	{
		indexName:     "fact_records_container_image_identity_workload_anchor_idx",
		catalogName:   "fact_records_container_image_identity_workload_anchor_idx",
		migrationName: "drop_fact_records_container_image_identity_workload_anchor_idx",
	},
	{
		indexName:     "fact_records_container_image_identity_repository_idx",
		catalogName:   "fact_records_container_image_identity_repository_idx",
		migrationName: "drop_fact_records_container_image_identity_repository_idx",
	},
}

// TestGenerationRetentionRowCountCacheMatchesOracleArms pins that the derived
// cache queries account for every single arm of generation.RowCountsQuery
// (cacheable owned + live volatile + 5 batch-dependent content-attribution = 48 total)
// and carry a positive versioned SchemaVersion fingerprint.
func TestGenerationRetentionRowCountCacheMatchesOracleArms(t *testing.T) {
	t.Parallel()

	q := generation.RowCountCacheQueries
	gotTotal := len(q.OwnedTables) + len(q.VolatileTables) + len(retentioncache.ContentTables())
	wantArms := strings.Count(generation.RowCountsQuery, " AS table_name")
	if gotTotal != wantArms {
		t.Fatalf("derived cache tables = %d (%d owned + %d volatile + %d content), want %d arms in generation.RowCountsQuery",
			gotTotal, len(q.OwnedTables), len(q.VolatileTables), len(retentioncache.ContentTables()), wantArms)
	}
	if len(q.OwnedTables) < 20 {
		t.Fatalf("owned tables = %d, want >= 20", len(q.OwnedTables))
	}
	if len(q.VolatileTables) != len(retentioncache.VolatileTables()) {
		t.Fatalf("volatile tables = %d, want %d", len(q.VolatileTables), len(retentioncache.VolatileTables()))
	}
	if q.SchemaVersion < 2 {
		t.Fatalf("SchemaVersion = %d, want >= 2", q.SchemaVersion)
	}
}
