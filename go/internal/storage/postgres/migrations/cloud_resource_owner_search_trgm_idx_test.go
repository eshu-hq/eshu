// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestCloudResourceOwnerSearchTrgmIdxMigrationShape pins migration 447 (#12223):
// one sole CREATE INDEX CONCURRENTLY statement on graph_node_owner using
// gin_trgm_ops over the exact 9-field lowercase concatenation and partial
// predicate matched by appendExtendedCloudResourceFilterConditions.
func TestCloudResourceOwnerSearchTrgmIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "cloud_resource_owner_search_trgm_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no cloud_resource_owner_search_trgm_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_search_trgm_idx ON graph_node_owner USING gin",
		"COALESCE(winning_row->>'name', '') || ' ' || uid || ' ' || COALESCE(winning_row->>'arn', '') || ' ' || COALESCE(winning_row->>'resource_type', '') || ' ' || COALESCE(winning_row->>'service_name', '') || ' ' || COALESCE(winning_row->>'service_kind', '') || ' ' || COALESCE(winning_row->>'region', '') || ' ' || COALESCE(winning_row->>'account_id', '') || ' ' || COALESCE(winning_row->>'state', '')",
		"gin_trgm_ops",
		"WHERE winning_row->>'resource_type' IS NOT NULL",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("migration SQL missing %q:\n%s", want, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
