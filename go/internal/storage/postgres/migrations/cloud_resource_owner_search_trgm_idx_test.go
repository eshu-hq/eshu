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

	want := "CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_search_trgm_idx" +
		" ON graph_node_owner USING gin (" + CloudResourceOwnerSearchTextSQL("") + " gin_trgm_ops)" +
		" WHERE " + CloudResourceOwnerSearchPartialWhere + ";"
	if code != want {
		t.Fatalf("migration SQL drifted from shared search expression:\ngot:  %s\nwant: %s", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
