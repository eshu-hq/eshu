// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestRelationshipReferenceSaltGitfsNonemptyMigrationIsMetadataOnly pins
// migration 029 as instant ADD COLUMN DDL. Combining ALTER TABLE with an
// unbatched UPDATE ... FROM fact_records held AccessExclusiveLock on
// relationship_reference_candidate_keys for the whole rewrite. Pre-029
// rows default FALSE, including any written in the bounded merge window
// when eshu-collector-git rolls out eshu-parser v0.5.0 ahead of core
// admission; the writer fills the flag on the next generation commit
// and no migration backfill is required.
func TestRelationshipReferenceSaltGitfsNonemptyMigrationIsMetadataOnly(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "029_relationship_reference_salt_gitfs_nonempty.sql")
	stripped := strings.ToUpper(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	if !containsSQLForTest(sql, "ADD COLUMN IF NOT EXISTS salt_gitfs_nonempty") {
		t.Fatal("029 must add salt_gitfs_nonempty with IF NOT EXISTS")
	}
	if strings.Contains(stripped, "UPDATE ") {
		t.Fatal("029 must not UPDATE relationship_reference_candidate_keys; keep the migration metadata-only")
	}
	if strings.Contains(stripped, "FROM FACT_RECORDS") {
		t.Fatal("029 must not scan fact_records")
	}
}
