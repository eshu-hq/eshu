// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
)

func TestBootstrapDefinitionsAreOrderedAndComplete(t *testing.T) {
	t.Parallel()

	defs := BootstrapDefinitions()
	if len(defs) != len(orderedBootstrapDefinitionNames) {
		t.Fatalf("BootstrapDefinitions() len = %d, want %d", len(defs), len(orderedBootstrapDefinitionNames))
	}

	for i, want := range orderedBootstrapDefinitionNames {
		if defs[i].Name != want {
			t.Fatalf("BootstrapDefinitions()[%d].Name = %q, want %q", i, defs[i].Name, want)
		}
	}

	for _, def := range defs {
		if strings.TrimSpace(def.Path) == "" {
			t.Fatalf("definition %q has empty path", def.Name)
		}
		if strings.TrimSpace(def.SQL) == "" {
			t.Fatalf("definition %q has empty SQL", def.Name)
		}
	}
}

func TestEnsureContentSearchIndexesAppliesOnlyTrigramIndexes(t *testing.T) {
	t.Parallel()

	exec := &contentSearchIndexScriptExecutor{rowsAffected: []int64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1}}
	if err := EnsureContentSearchIndexes(context.Background(), exec); err != nil {
		t.Fatalf("EnsureContentSearchIndexes() error = %v, want nil", err)
	}
	statement := strings.Join(exec.statements, "\n")
	if !strings.Contains(statement, "content_files_content_trgm_idx") {
		t.Fatal("content search index SQL missing file trigram index")
	}
	if !strings.Contains(statement, "content_entities_source_trgm_idx") {
		t.Fatal("content search index SQL missing entity trigram index")
	}
	if !strings.Contains(statement, "content_entities_name_trgm_idx") {
		t.Fatal("content search index SQL missing entity name trigram index")
	}
	if !strings.Contains(statement, "content_files_relative_path_trgm_idx") {
		t.Fatal("content search index SQL missing relative-path trigram index")
	}
	if strings.Contains(statement, "CREATE TABLE") {
		t.Fatal("content search index SQL unexpectedly creates tables")
	}
}

func TestContentStoreSearchIndexSchemaSQLKeepsExactTrigramGINs(t *testing.T) {
	t.Parallel()

	const dropDisproven = "dropping or replacing content pg_trgm GIN indexes is inaccurate (issues #4862/#4980/#7033): " +
		"the exact indexes are load-bearing for all-repo substring and code-topic reads"

	sql := contentStoreSearchIndexSchemaSQL

	if !containsSQLForTest(sql, "content_files_content_trgm_idx") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing content_files_content_trgm_idx: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "gin (content gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing gin (content gin_trgm_ops): %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_entities_source_trgm_idx") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing content_entities_source_trgm_idx: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "gin (source_cache gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing gin (source_cache gin_trgm_ops): %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_entities_name_trgm_idx") || !containsSQLForTest(sql, "gin (entity_name gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing entity-name GIN: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_files_relative_path_trgm_idx") || !containsSQLForTest(sql, "gin (relative_path gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing relative-path GIN: %s", dropDisproven)
	}
}
