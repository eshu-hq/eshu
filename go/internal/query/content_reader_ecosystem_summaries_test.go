// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"database/sql/driver"
	"testing"
	"time"
)

// TestContentReaderRepositoriesCoverageReadsWholeSetInBoundedStatements
// proves the ecosystem batch summary read serves a whole repository set
// from one rollup statement plus one grouped file pass and one grouped
// entity pass for rollup misses only. The recording-DB rig serves results
// strictly in order, so a per-repository statement would consume the wrong
// result and fail. Every statement must bound itself to the requested set
// through repo_id = ANY($1).
func TestContentReaderRepositoriesCoverageReadsWholeSetInBoundedStatements(t *testing.T) {
	t.Parallel()

	indexedAt := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	db := openContentReaderTestDB(t, []contentReaderQueryResult{
		{
			columns: []string{"repo_id", "file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
			rows: [][]driver.Value{{
				"repo-a",
				int64(57),
				int64(737),
				indexedAt,
				indexedAt,
				[]byte(`[{"language":"hcl","file_count":40},{"language":"yaml","file_count":17}]`),
				[]byte(`[{"entity_type":"TerraformResource","count":500}]`),
			}},
			queryContains: []string{"FROM repository_content_coverage_summaries", "repo_id = ANY($1)"},
		},
		{
			columns: []string{"repo_id", "language", "file_count", "indexed_at"},
			rows: [][]driver.Value{
				{"repo-b", "go", int64(3), indexedAt},
			},
			queryContains: []string{"FROM content_files", "repo_id = ANY($1)", "GROUP BY repo_id"},
		},
		{
			columns: []string{"repo_id", "entity_type", "entity_count", "indexed_at"},
			rows: [][]driver.Value{
				{"repo-b", "Function", int64(4), indexedAt},
			},
			queryContains: []string{"FROM content_entities", "repo_id = ANY($1)", "GROUP BY repo_id, entity_type"},
		},
	})

	coverages, err := NewContentReader(db).RepositoriesCoverage(t.Context(), []string{"repo-a", "repo-b", "repo-a"})
	if err != nil {
		t.Fatalf("RepositoriesCoverage() error = %v, want nil", err)
	}
	if len(coverages) != 2 {
		t.Fatalf("coverages = %d repositories, want 2 (duplicate input deduplicated)", len(coverages))
	}
	rollup := coverages["repo-a"]
	if !rollup.Available || rollup.FileCount != 57 || rollup.EntityCount != 737 {
		t.Fatalf("rollup coverage = %+v, want 57 files and 737 entities", rollup)
	}
	if len(rollup.Languages) != 2 || rollup.Languages[0].Language != "hcl" {
		t.Fatalf("rollup languages = %+v, want hcl first", rollup.Languages)
	}
	if len(rollup.EntityTypes) != 1 || rollup.EntityTypes[0].EntityType != "TerraformResource" || rollup.EntityTypes[0].Count != 500 {
		t.Fatalf("rollup entity types = %+v, want TerraformResource x500", rollup.EntityTypes)
	}
	fallback := coverages["repo-b"]
	if !fallback.Available || fallback.FileCount != 3 || fallback.EntityCount != 4 {
		t.Fatalf("fallback coverage = %+v, want 3 files and 4 entities from grouped passes", fallback)
	}
	if len(fallback.Languages) != 1 || fallback.Languages[0].Language != "go" {
		t.Fatalf("fallback languages = %+v, want go", fallback.Languages)
	}
	if len(fallback.EntityTypes) != 1 || fallback.EntityTypes[0].EntityType != "Function" {
		t.Fatalf("fallback entity types = %+v, want Function", fallback.EntityTypes)
	}
}
