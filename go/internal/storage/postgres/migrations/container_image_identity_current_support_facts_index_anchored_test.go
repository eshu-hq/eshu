// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestContainerImageIdentityCurrentSupportFactsIndexAnchoredMigrationShape pins
// migration 424 (#12151): index-anchored per-scope UNION arms with
// active_v3_states as the sole outer relation of v3_matched_keys, materialized
// source_repository_ids pre-filter, derived-scope exclusion on both branches,
// and an InitPlan EXISTS gate on legacy_candidates.
func TestContainerImageIdentityCurrentSupportFactsIndexAnchoredMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "container_image_identity_current_support_facts_index_anchored" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no container_image_identity_current_support_facts_index_anchored migration")
	}
	if found.PublicOnly {
		t.Fatal("migration 424 must not be PublicOnly (matches migration 262)")
	}

	sql := found.SQL
	want := []string{
		"CREATE OR REPLACE FUNCTION container_image_identity_current_support_facts_for(",
		"LANGUAGE sql",
		"STABLE",
		"SECURITY INVOKER",
		"PARALLEL SAFE",
		"cursor_parts AS MATERIALIZED",
		"cursor_boundary AS MATERIALIZED",
		"active_v3_states AS MATERIALIZED",
		"state.scope_id NOT LIKE 'image://derived/%'",
		"ORDER BY convert_to(state.scope_id, 'UTF8')",
		"active_v3_set_ids AS MATERIALIZED",
		"v3_source_repo_matches AS MATERIALIZED",
		"s4.set_id = ANY(aset.ids)",
		"s4.source_repository_ids && $4",
		"v3_matched_keys AS MATERIALIZED",
		"FROM active_v3_states AS state\n    CROSS JOIN LATERAL (",
		"FROM cursor_boundary AS cursor\n        CROSS JOIN (",
		"s1.set_id = state.active_set_id",
		"s1.digest = ANY($1)",
		"s2.set_id = state.active_set_id",
		"s2.image_ref = ANY($2)",
		"s3.set_id = state.active_set_id",
		"s3.repository_id = ANY($3)",
		"FROM v3_source_repo_matches AS s4",
		"state.scope_id = ANY($5)",
		"v3_candidates AS MATERIALIZED",
		"FROM v3_matched_keys AS keyed\n    CROSS JOIN LATERAL (",
		"WHERE s.set_id = keyed.set_id\n          AND s.digest = keyed.digest\n          AND s.support_id = keyed.support_id\n        LIMIT 1",
		"legacy_present AS MATERIALIZED",
		"WHERE fact.fact_kind = 'reducer_container_image_identity'\n          AND NOT fact.is_tombstone",
		"legacy_candidates AS MATERIALIZED",
		"WHERE (SELECT has_rows FROM legacy_present)",
		"AND state.active_set_id IS NULL",
		"selected_support_candidates AS MATERIALIZED",
		"selected_supports AS MATERIALIZED",
	}
	for _, marker := range want {
		if !strings.Contains(sql, marker) {
			t.Errorf("migration 424 missing required marker %q", marker)
		}
	}

	// Verify both branches exclude image://derived/% scopes.
	if got := strings.Count(sql, "state.scope_id NOT LIKE 'image://derived/%'"); got != 2 {
		t.Errorf("derived-scope exclusion count = %d, want 2 (v3 and legacy)", got)
	}

	// Verify zero indexes created and no INNER JOIN on legacy_present.
	for _, forbidden := range []string{
		"CREATE INDEX",
		"JOIN legacy_present",
		"UNION ALL\n            SELECT s2.",
		"UNION ALL\n            SELECT s3.",
		"UNION ALL\n            SELECT s4.",
		"UNION ALL\n            SELECT s5.",
	} {
		if strings.Contains(sql, forbidden) {
			t.Errorf("migration 424 contains forbidden fragment %q", forbidden)
		}
	}
}
