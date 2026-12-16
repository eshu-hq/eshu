// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestFactWorkItemsNVDBaselineLiveIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_work_items_nvd_baseline_live_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_work_items_nvd_baseline_live_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, needle := range []string{
		`CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_nvd_baseline_live_idx ON fact_work_items (scope_id COLLATE "C", generation_id)`,
		"WHERE stage = 'reducer'",
		"AND status IN ('pending', 'retrying', 'claimed', 'running')",
		"AND generation_id <> ''",
		"AND strpos(scope_id, 'vuln-intel://nvd/_baseline/') = 1",
	} {
		if !strings.Contains(code, needle) {
			t.Fatalf("migration SQL missing %q in %s", needle, code)
		}
	}
	for _, forbidden := range []string{"BEGIN;", "COMMIT;"} {
		if strings.Contains(strings.ToUpper(code), forbidden) {
			t.Fatalf("concurrent index migration must not contain %q", forbidden)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
