// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestSecurityScanningAlertCoverageMigrationShape pins migration 534
// (#12785): the per-(scope, kind, provider) coverage table, its scope
// cascade, fencing columns, state vocabulary, and read index.
func TestSecurityScanningAlertCoverageMigrationShape(t *testing.T) {
	t.Parallel()

	var code string
	for _, def := range BootstrapDefinitions() {
		if def.Name == "security_scanning_alert_coverage_current" {
			code = strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
			code = sqlWhitespacePattern.ReplaceAllString(code, " ")
			code = strings.ReplaceAll(strings.ReplaceAll(code, "( ", "("), " )", ")")
			break
		}
	}
	if code == "" {
		t.Fatal("BootstrapDefinitions() has no security_scanning_alert_coverage_current migration")
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS security_scanning_alert_coverage_current (",
		"scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE",
		"fencing_token BIGINT NOT NULL DEFAULT 0",
		"coverage_state TEXT NOT NULL",
		"PRIMARY KEY (scope_id, alert_kind, provider)",
		"CHECK (coverage_state IN ('complete', 'incomplete'))",
		"CHECK (alert_kind IN ('code_scanning', 'secret_scanning'))",
		"ON security_scanning_alert_coverage_current (scope_id, alert_kind, coverage_state);",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration SQL missing %q", want)
		}
	}
}
