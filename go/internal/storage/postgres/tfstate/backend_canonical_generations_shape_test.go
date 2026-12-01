// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"strings"
	"testing"
)

// TestTerraformBackendCanonicalQueriesConstrainRepoLocalPathsByGeneration pins
// the #11901 query shape for both canonical Terraform backend readers:
// backend_generations is MATERIALIZED, repo_local_paths joins distinct
// (scope_id, generation_id) pairs rather than scanning every historical
// generation of a scope, and backend_with_path pre-joins repo_local_paths
// before the outer fact_records arm.
func TestTerraformBackendCanonicalQueriesConstrainRepoLocalPathsByGeneration(t *testing.T) {
	t.Parallel()

	queries := []struct {
		name string
		sql  string
	}{
		{"listTerraformBackendCanonicalRowsQuery", listTerraformBackendCanonicalRowsQuery},
		{"ActiveTerraformBackendCanonicalQuery", ActiveTerraformBackendCanonicalQuery},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			required := []string{
				"WITH backend_generations AS MATERIALIZED (",
				"repo_local_paths AS MATERIALIZED (",
				"SELECT DISTINCT scope_id, generation_id",
				"FROM backend_generations",
				") AS bg",
				"JOIN fact_records AS repository",
				"repository.scope_id = bg.scope_id",
				"repository.generation_id = bg.generation_id",
				"backend_with_path AS MATERIALIZED (",
				"FROM backend_with_path AS backend",
			}
			for _, fragment := range required {
				if !strings.Contains(tc.sql, fragment) {
					t.Errorf("%s missing required fragment %q", tc.name, fragment)
				}
			}
			if strings.Contains(tc.sql, "repository.scope_id IN (SELECT scope_id FROM backend_generations)") {
				t.Errorf("%s still contains unconstrained scope_id IN subquery in repo_local_paths", tc.name)
			}
			outerIdx := strings.Index(tc.sql, "FROM backend_with_path AS backend")
			if outerIdx < 0 {
				t.Fatalf("%s missing outer arm FROM backend_with_path AS backend", tc.name)
			}
			if strings.Contains(tc.sql[outerIdx:], "repo_local_paths") {
				t.Errorf("%s still references repo_local_paths in the outer SELECT instead of pre-joining in backend_with_path", tc.name)
			}
		})
	}
}
