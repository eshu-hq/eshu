// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestFactRecordSchemaDroppedStableKeyIndex asserts that factRecordSchemaSQL
// no longer creates fact_records_stable_key_idx but still creates the
// neighboring collector_status_active_idx and active_repository_idx.
func TestFactRecordSchemaDroppedStableKeyIndex(t *testing.T) {
	t.Parallel()

	if containsSQLForTest(factRecordSchemaSQL, "fact_records_stable_key_idx") {
		t.Fatal("factRecordSchemaSQL must not contain fact_records_stable_key_idx; " +
			"remove the CREATE INDEX lines from schema_fact_records.go")
	}

	// Neighbor indexes must still be present.
	for _, want := range []string{
		"fact_records_collector_status_active_idx",
		"fact_records_active_repository_idx",
	} {
		if !containsSQLForTest(factRecordSchemaSQL, want) {
			t.Fatalf("factRecordSchemaSQL missing neighbor index %q", want)
		}
	}
}

// TestFactRecordSchemaIncludesConsolidatedReadIndexes asserts that every
// consolidated index fragment in schema_fact_records_indexes.go remains wired
// into factRecordSchemaSQL in bootstrap order.
func TestFactRecordSchemaIncludesConsolidatedReadIndexes(t *testing.T) {
	t.Parallel()

	orderedFragments := []string{
		"fact_records_documentation_sources_observed_idx",
		"fact_records_terraform_backends_active_idx",
		"fact_records_terraform_backends_outer_leg_idx",
		"fact_records_crossplane_xrd_entity_idx",
		"fact_records_vulnerability_active_cve_lookup_v2_idx",
		"fact_records_incident_context_record_lookup_idx",
		"fact_records_service_catalog_operational_link_url_idx",
		"fact_records_work_item_record_key_idx",
		"fact_records_code_flow_repo_idx",
		"fact_records_vuln_pkg_eco_scope_gen_active_idx",
		"eshu_sci_foreign_member_tokens_v4",
		"fact_records_secrets_iam_trust_chain_idx",
		"fact_records_terraform_remote_state_readers_idx",
	}

	prevIdx := -1
	for _, name := range orderedFragments {
		idx := strings.Index(factRecordSchemaSQL, name)
		if idx < 0 {
			t.Fatalf("factRecordSchemaSQL missing consolidated index/function %q", name)
		}
		if idx <= prevIdx {
			t.Fatalf("factRecordSchemaSQL bootstrap order drifted at %q (pos %d <= prev %d)", name, idx, prevIdx)
		}
		prevIdx = idx
	}
}
