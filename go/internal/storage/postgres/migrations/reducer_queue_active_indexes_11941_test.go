// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"strings"
	"testing"
)

// TestReducerQueueActiveIndexes11941MigrationShapes pins migrations
// 547-550 (#11941): each file holds exactly one CONCURRENTLY statement --
// two partial active-queue indexes on fact_work_items, one covering
// active-generation index on ingestion_scopes, and the concurrent drop
// of the superseded reducer conflict claim index.
func TestReducerQueueActiveIndexes11941MigrationShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		defName  string
		basename string
		wantSQL  string
	}{
		{
			defName:  "fact_work_items_reducer_active_claim_idx",
			basename: "547_fact_work_items_reducer_active_claim_idx.sql",
			wantSQL: "CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_reducer_active_claim_idx" +
				" ON fact_work_items (domain, status, visible_at)" +
				" WHERE stage = 'reducer' AND status IN ('pending', 'retrying', 'claimed', 'running');",
		},
		{
			defName:  "fact_work_items_reducer_live_fence_idx",
			basename: "548_fact_work_items_reducer_live_fence_idx.sql",
			wantSQL: "CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_reducer_live_fence_idx" +
				" ON fact_work_items (status)" +
				" WHERE stage = 'reducer' AND status IN ('claimed', 'running');",
		},
		{
			defName:  "ingestion_scopes_active_gen_scope_cover_idx",
			basename: "549_ingestion_scopes_active_gen_scope_cover_idx.sql",
			wantSQL: "CREATE INDEX CONCURRENTLY IF NOT EXISTS ingestion_scopes_active_gen_scope_cover_idx" +
				" ON ingestion_scopes (active_generation_id) INCLUDE (scope_id)" +
				" WHERE active_generation_id IS NOT NULL;",
		},
		{
			defName:  "drop_fact_work_items_reducer_conflict_claim_idx",
			basename: "550_drop_fact_work_items_reducer_conflict_claim_idx.sql",
			wantSQL:  "DROP INDEX CONCURRENTLY IF EXISTS fact_work_items_reducer_conflict_claim_idx;",
		},
	}

	byName := make(map[string]Definition, len(cases))
	for _, def := range BootstrapDefinitions() {
		byName[def.Name] = def
	}
	for _, tc := range cases {
		found, ok := byName[tc.defName]
		if !ok {
			t.Fatalf("BootstrapDefinitions() has no %s migration", tc.defName)
		}
		if got := path.Base(found.Path); got != tc.basename {
			t.Fatalf("%s migration path basename = %q, want %q", tc.defName, got, tc.basename)
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		code = strings.ReplaceAll(code, " )", ")")
		if code != tc.wantSQL {
			t.Fatalf("%s migration SQL drifted:\ngot:  %s\nwant: %s", tc.defName, code, tc.wantSQL)
		}
		if strings.Count(code, ";") != 1 {
			t.Fatalf("%s migration must hold exactly one statement, got %d semicolons",
				tc.defName, strings.Count(code, ";"))
		}
	}
}
