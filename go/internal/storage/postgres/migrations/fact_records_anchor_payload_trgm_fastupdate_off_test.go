// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestFactRecordsAnchorPayloadTrgmFastupdateOffMigrationShape pins the #12010
// fastupdate = off migration for fact_records_anchor_payload_trgm_idx: one
// catalog-only ALTER INDEX statement (non-blocking SHARE UPDATE EXCLUSIVE, no
// rewrite, no DML) matching migration 341's fastupdate = off doctrine.
func TestFactRecordsAnchorPayloadTrgmFastupdateOffMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_records_anchor_payload_trgm_fastupdate_off" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_records_anchor_payload_trgm_fastupdate_off migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	const want = "ALTER INDEX IF EXISTS fact_records_anchor_payload_trgm_idx SET (fastupdate = off);"
	if code != want {
		t.Fatalf("migration statement =\n%q\nwant exactly\n%q", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
