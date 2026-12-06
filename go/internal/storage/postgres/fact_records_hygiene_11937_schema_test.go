// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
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

// TestFactRecords11937RetiredIndexes pins the #11937 retirement of nine dead
// legacy/post-358 fact_records indexes: none remain in Go bootstrap DDL, each
// has its own sole-statement DROP INDEX CONCURRENTLY IF EXISTS migration, and
// every required surviving index stays intact.
func TestFactRecords11937RetiredIndexes(t *testing.T) {
	t.Parallel()

	defsByName := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defsByName[def.Name] = def
	}

	for _, retired := range retired11937FactRecordIndexes {
		if strings.Contains(factRecordSchemaSQL, retired.indexName) {
			t.Errorf("factRecordSchemaSQL must not recreate retired index %s", retired.indexName)
		}
		def, ok := defsByName[retired.migrationName]
		if !ok {
			t.Errorf("drop migration %s missing from BootstrapDefinitions()", retired.migrationName)
			continue
		}
		if want := "DROP INDEX CONCURRENTLY IF EXISTS " + retired.indexName + ";"; !strings.Contains(def.SQL, want) {
			t.Errorf("migration %s missing %q:\n%s", retired.migrationName, want, def.SQL)
		}
		if !coordination.IsSoleConcurrentIndexStatement(def.SQL) {
			t.Errorf("migration %s is not a sole concurrent-index statement:\n%s", retired.migrationName, def.SQL)
		}
	}

	// Required surviving indexes and token function must remain intact.
	for _, surviving := range []string{
		"fact_records_supply_chain_impact_active_scan_idx",
		"fact_records_supply_chain_impact_winners_keyed_idx",
		"fact_records_vulnerability_active_cve_lookup_v2_idx",
		"fact_records_vulnerability_active_advisory_lookup_v2_idx",
		"fact_records_vulnerability_active_ghsa_lookup_v2_idx",
		"fact_records_vulnerability_active_package_lookup_v2_idx",
		"fact_records_vulnerability_active_purl_lookup_v2_idx",
		"eshu_sci_foreign_member_tokens_v4",
	} {
		if !strings.Contains(factRecordSchemaSQL, surviving) {
			t.Errorf("factRecordSchemaSQL missing required surviving object %q", surviving)
		}
	}
}

// TestFactRecords11937Part1BRetiredIndexes pins the #11937 Part 1B retirement
// of six verified zero-scan fact_records indexes in migrations 435-440: none
// remain in Go bootstrap DDL, each has its own sole-statement DROP INDEX
// CONCURRENTLY IF EXISTS migration (with the full 66-byte DDL identifier for
// 438 matching 003a), and every required replacement/neighbor index stays intact.
func TestFactRecords11937Part1BRetiredIndexes(t *testing.T) {
	t.Parallel()

	defsByName := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defsByName[def.Name] = def
	}

	for _, retired := range retired11937Part1BFactRecordIndexes {
		if strings.Contains(factRecordSchemaSQL, retired.indexName) || strings.Contains(factRecordSchemaSQL, retired.catalogName) {
			t.Errorf("factRecordSchemaSQL must not recreate retired Part 1B index %s (%s)", retired.indexName, retired.catalogName)
		}
		def, ok := defsByName[retired.migrationName]
		if !ok {
			t.Errorf("drop migration %s missing from BootstrapDefinitions()", retired.migrationName)
			continue
		}
		if want := "DROP INDEX CONCURRENTLY IF EXISTS " + retired.indexName + ";"; !strings.Contains(def.SQL, want) {
			t.Errorf("migration %s missing %q:\n%s", retired.migrationName, want, def.SQL)
		}
		if !coordination.IsSoleConcurrentIndexStatement(def.SQL) {
			t.Errorf("migration %s is not a sole concurrent-index statement:\n%s", retired.migrationName, def.SQL)
		}
	}

	// Required surviving replacement and sibling indexes must remain intact.
	for _, surviving := range []string{
		"fact_records_active_package_dependency_folded_entity_idx",
		"fact_records_work_item_record_key_idx",
		"fact_records_container_image_identity_digest_idx",
		"fact_records_container_image_identity_ref_idx",
		"fact_records_container_image_identity_outcome_idx",
	} {
		if !strings.Contains(factRecordSchemaSQL, surviving) {
			t.Errorf("factRecordSchemaSQL missing required surviving object %q", surviving)
		}
	}
}

// TestGenerationRetentionRowCountCacheMatchesOracleArms pins that the derived
// cache queries account for every single arm of generationRetentionRowCountsQuery
// (cacheable owned + live volatile + 5 batch-dependent content-attribution = 48 total)
// and carry a positive versioned SchemaVersion fingerprint.
func TestGenerationRetentionRowCountCacheMatchesOracleArms(t *testing.T) {
	t.Parallel()

	q := generationRetentionRowCountCacheQueries
	gotTotal := len(q.OwnedTables) + len(q.VolatileTables) + len(retentioncache.ContentTables())
	wantArms := strings.Count(generationRetentionRowCountsQuery, " AS table_name")
	if gotTotal != wantArms {
		t.Fatalf("derived cache tables = %d (%d owned + %d volatile + %d content), want %d arms in generationRetentionRowCountsQuery",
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
