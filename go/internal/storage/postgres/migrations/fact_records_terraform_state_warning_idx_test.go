// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestFactRecordsTerraformStateWarningIdxMigrationShape pins migration 417
// (#12029): one sole CREATE INDEX CONCURRENTLY statement on fact_records
// covering (scope_id, observed_at DESC, fact_id DESC) WHERE fact_kind =
// 'terraform_state_warning' (generation-blind, no is_tombstone predicate).
// Keeping it the sole statement in the file lets the migrator lift
// lock_timeout per #7004.
func TestFactRecordsTerraformStateWarningIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_records_terraform_state_warning_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_records_terraform_state_warning_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	const want = "CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_warning_idx ON fact_records (scope_id, observed_at DESC, fact_id DESC) WHERE fact_kind = 'terraform_state_warning';"
	if code != want {
		t.Fatalf("migration statement =\n%q\nwant exactly\n%q", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
