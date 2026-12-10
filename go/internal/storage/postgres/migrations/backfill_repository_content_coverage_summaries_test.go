// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestBackfillRepositoryContentCoverageSummariesMigrationShape pins migration
// 475 (#12415): an idempotent FULL OUTER JOIN backfill populating
// repository_content_coverage_summaries from pre-existing content_files and
// content_entities rows without overwriting existing rows (ON CONFLICT DO NOTHING).
func TestBackfillRepositoryContentCoverageSummariesMigrationShape(t *testing.T) {
	t.Parallel()

	defs := BootstrapDefinitions()
	tableIdx, backfillIdx := -1, -1
	var backfillSQL string
	for i, def := range defs {
		switch def.Name {
		case "repository_content_coverage_summaries":
			tableIdx = i
		case "backfill_repository_content_coverage_summaries":
			backfillIdx = i
			backfillSQL = def.SQL
		}
	}
	if tableIdx < 0 {
		t.Fatal("BootstrapDefinitions() missing repository_content_coverage_summaries")
	}
	if backfillIdx < 0 {
		t.Fatal("BootstrapDefinitions() missing backfill_repository_content_coverage_summaries")
	}
	if backfillIdx <= tableIdx {
		t.Fatalf("backfill_repository_content_coverage_summaries index = %d, want after table creation at %d", backfillIdx, tableIdx)
	}

	normalized := strings.ToLower(sqlWhitespacePattern.ReplaceAllString(sqlLineCommentPattern.ReplaceAllString(backfillSQL, ""), " "))
	for _, want := range []string{
		"insert into repository_content_coverage_summaries",
		"from content_files",
		"from content_entities",
		"coalesce(language, 'unknown')",
		"jsonb_build_object('language', language, 'file_count', file_count)",
		"order by file_count desc, language asc",
		"jsonb_build_object('entity_type', entity_type, 'count', entity_count)",
		"order by entity_count desc, entity_type asc",
		"full outer join",
		"coalesce(ft.repo_id, et.repo_id)",
		"coalesce(ft.file_count, 0)",
		"coalesce(et.entity_count, 0)",
		"coalesce(ft.languages, '[]'::jsonb)",
		"coalesce(et.entity_types, '[]'::jsonb)",
		"on conflict (repo_id) do nothing",
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("migration 475 SQL missing %q:\n%s", want, backfillSQL)
		}
	}
	if strings.Contains(normalized, "do update") {
		t.Errorf("migration 475 SQL must use ON CONFLICT (repo_id) DO NOTHING, not DO UPDATE:\n%s", backfillSQL)
	}
}
