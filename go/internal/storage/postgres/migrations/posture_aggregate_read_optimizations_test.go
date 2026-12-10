// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestPostureAggregateReadOptimizationMigrationsShape pins migrations 478 and
// 479 (#12415):
//   - 478 replaces container_image_identity_current_supports with a
//     legacy_facts AS MATERIALIZED subquery inside the second UNION ALL branch
//     so outer predicates still push down into the first (v3 supports) arm while
//     the legacy arm drives from fact_records partial indexes.
//   - 479 is a sole CREATE INDEX CONCURRENTLY statement adding the covering
//     partial rollup index supply_chain_impact_winners_rollup_cover_idx.
func TestPostureAggregateReadOptimizationMigrationsShape(t *testing.T) {
	t.Parallel()

	defs := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defs[def.Name] = def
	}

	viewDef, ok := defs["container_image_identity_current_supports_legacy_materialized"]
	if !ok {
		t.Fatal("BootstrapDefinitions() missing migration 478 (container_image_identity_current_supports_legacy_materialized)")
	}
	if viewDef.PublicOnly {
		t.Fatal("migration 478 must not be PublicOnly")
	}
	for _, want := range []string{
		"CREATE OR REPLACE VIEW container_image_identity_current_supports",
		"WITH (security_invoker = true)",
		"WITH legacy_facts AS MATERIALIZED (",
		"WHERE fact.fact_kind = 'reducer_container_image_identity'",
		"AND NOT fact.is_tombstone",
		"AND COALESCE(fact.payload->>'digest', '') <> ''",
		"AND state.active_set_id IS NULL",
	} {
		if !strings.Contains(viewDef.SQL, want) {
			t.Errorf("migration 478 missing required marker %q", want)
		}
	}
	// Ensure WITH legacy_facts appears AFTER UNION ALL so the top-level view
	// remains a plain UNION ALL and outer quals push down into arm 1.
	unionIdx := strings.Index(viewDef.SQL, "UNION ALL")
	cteIdx := strings.Index(viewDef.SQL, "WITH legacy_facts AS MATERIALIZED")
	if unionIdx < 0 || cteIdx < 0 || cteIdx < unionIdx {
		t.Fatalf("migration 478 must place legacy_facts CTE inside the second UNION ALL branch (union=%d, cte=%d)", unionIdx, cteIdx)
	}

	idxDef, ok := defs["supply_chain_impact_winners_rollup_cover_idx"]
	if !ok {
		t.Fatal("BootstrapDefinitions() missing migration 479 (supply_chain_impact_winners_rollup_cover_idx)")
	}
	if idxDef.PublicOnly {
		t.Fatal("migration 479 must not be PublicOnly")
	}
	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(idxDef.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")
	wantIdx := "CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_rollup_cover_idx" +
		" ON supply_chain_impact_canonical_winners (impact_status, severity_bucket, priority_bucket)" +
		" INCLUDE (repository_id, package_id, suppression_state, suppression_expires_at, winner_fact_id)" +
		" WHERE winner_scope_id NOT LIKE 'image://derived/%';"
	if code != wantIdx {
		t.Fatalf("migration 479 SQL drifted:\ngot:  %s\nwant: %s", code, wantIdx)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration 479 must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
