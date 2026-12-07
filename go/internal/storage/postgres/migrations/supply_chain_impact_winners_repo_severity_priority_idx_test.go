// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestSupplyChainImpactWinnersRepoSeverityPriorityIdxMigrationShape pins
// migration 451 (#12313): one sole CREATE INDEX CONCURRENTLY statement on
// supply_chain_impact_canonical_winners over
// (repository_id, severity_bucket, priority_score DESC, finding_id).
func TestSupplyChainImpactWinnersRepoSeverityPriorityIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "supply_chain_impact_winners_repo_severity_priority_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no supply_chain_impact_winners_repo_severity_priority_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	want := "CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_repo_severity_priority_idx" +
		" ON supply_chain_impact_canonical_winners (repository_id, severity_bucket, priority_score DESC, finding_id);"
	if code != want {
		t.Fatalf("migration SQL drifted:\ngot:  %s\nwant: %s", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
