// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestContentSearchSourcePartialIdxMigrationShape pins migrations 525 and 526
// (#12975): each file is one CREATE INDEX CONCURRENTLY statement whose WHERE
// predicate is byte-identical to the predicate the query emits, so the
// planner can prove the partial index applies.
func TestContentSearchSourcePartialIdxMigrationShape(t *testing.T) {
	t.Parallel()
	byPath := map[string]string{}
	for _, def := range BootstrapDefinitions() {
		byPath[def.Path] = def.SQL
	}
	filesSQL, ok := byPath["go/internal/storage/postgres/migrations/525_content_files_source_content_lower_trgm_idx.sql"]
	if !ok {
		t.Fatal("migration 525 not embedded")
	}
	wantFiles := "CREATE INDEX CONCURRENTLY IF NOT EXISTS content_files_source_content_lower_trgm_idx\n" +
		"    ON content_files USING gin (content_lower gin_trgm_ops)\n" +
		"    WHERE " + ContentFilesSourceOnlyPredicateSQL("") + ";"
	if !strings.Contains(filesSQL, wantFiles) {
		t.Fatalf("525 SQL missing want:\n%s\n--- got:\n%s", wantFiles, filesSQL)
	}
	if n := strings.Count(filesSQL, "CREATE INDEX"); n != 1 {
		t.Fatalf("525 CREATE INDEX count = %d, want 1 sole statement", n)
	}
	entitiesSQL, ok := byPath["go/internal/storage/postgres/migrations/526_content_entities_source_non_lockfile_trgm_idx.sql"]
	if !ok {
		t.Fatal("migration 526 not embedded")
	}
	wantEntities := "CREATE INDEX CONCURRENTLY IF NOT EXISTS content_entities_source_non_lockfile_trgm_idx\n" +
		"    ON content_entities USING gin (source_cache gin_trgm_ops)\n" +
		"    WHERE " + ContentEntitiesNonLockfilePredicateSQL("") + ";"
	if !strings.Contains(entitiesSQL, wantEntities) {
		t.Fatalf("526 SQL missing want:\n%s\n--- got:\n%s", wantEntities, entitiesSQL)
	}
	if n := strings.Count(entitiesSQL, "CREATE INDEX"); n != 1 {
		t.Fatalf("526 CREATE INDEX count = %d, want 1 sole statement", n)
	}
}
