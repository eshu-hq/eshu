// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestFactRecordsTerraformStateResourceMultiCloudIdentityIdxMigrationShape
// pins migration 441 (#12219): one sole CREATE INDEX CONCURRENTLY statement on
// fact_records indexing GCP (//...) and Azure (/subscriptions/... lower-folded)
// active non-tombstone managed terraform_state_resource identities. Keeping it
// the sole statement in the file lets the migrator execute it in autocommit
// mode without transaction-block rejection.
func TestFactRecordsTerraformStateResourceMultiCloudIdentityIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_records_terraform_state_resource_multicloud_identity_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_records_terraform_state_resource_multicloud_identity_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_resource_multicloud_identity_idx ON fact_records",
		"fact_kind = 'terraform_state_resource'",
		"is_tombstone = FALSE",
		"COALESCE(NULLIF(btrim(payload->>'mode'), ''), 'managed') = 'managed'",
		"regexp_replace(",
		`//\1.googleapis.com/\2`,
		"LIKE '/subscriptions/%'",
		"LIKE '//%'",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("migration SQL missing %q:\n%s", want, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
