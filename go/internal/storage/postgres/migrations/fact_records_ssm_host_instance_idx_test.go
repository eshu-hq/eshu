// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestFactRecordsSSMHostInstanceIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_records_ssm_host_instance_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_records_ssm_host_instance_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, needle := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_ssm_host_instance_idx ON fact_records",
		"(payload->>'instance_id'), fact_kind",
		"'aws_ssm_host_application'",
		"'aws_ssm_host_platform'",
		"is_tombstone = FALSE",
	} {
		if !strings.Contains(code, needle) {
			t.Fatalf("migration SQL missing %q in %s", needle, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
