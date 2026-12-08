// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestDNSRecordsCurrentScopeKeysetIdxMigrationShape pins migration 460 (#12222):
// one sole CREATE INDEX CONCURRENTLY statement on dns_records_current over
// (scope_id, normalized_record_name, record_type, hosted_zone_id, record_uid).
func TestDNSRecordsCurrentScopeKeysetIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "dns_records_current_scope_keyset_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no dns_records_current_scope_keyset_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	want := "CREATE INDEX CONCURRENTLY IF NOT EXISTS dns_records_current_scope_keyset_idx" +
		" ON dns_records_current (scope_id, normalized_record_name, record_type, hosted_zone_id, record_uid);"
	if code != want {
		t.Fatalf("migration SQL drifted:\ngot:  %s\nwant: %s", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
