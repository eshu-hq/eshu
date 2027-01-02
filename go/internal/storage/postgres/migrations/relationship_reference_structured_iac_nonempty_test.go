// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestRelationshipReferenceStructuredIACNonemptyMigrationIsMetadataOnly pins
// migration 032 as instant ADD COLUMN DDL. Combining ALTER TABLE with an
// unbatched UPDATE ... FROM fact_records would hold AccessExclusiveLock on
// relationship_reference_candidate_keys for the whole rewrite. Pre-032 rows
// default FALSE and self-heal on the next generation commit, when the writer
// sets the flags from structured Crossplane and CloudFormation buckets.
func TestRelationshipReferenceStructuredIACNonemptyMigrationIsMetadataOnly(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "032_relationship_reference_structured_iac_nonempty.sql")
	stripped := strings.ToUpper(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	if !containsSQLForTest(sql, "ADD COLUMN IF NOT EXISTS crossplane_packages_nonempty") {
		t.Fatal("032 must add crossplane_packages_nonempty with IF NOT EXISTS")
	}
	if !containsSQLForTest(sql, "ADD COLUMN IF NOT EXISTS cloudformation_nonempty") {
		t.Fatal("032 must add cloudformation_nonempty with IF NOT EXISTS")
	}
	if strings.Contains(stripped, "UPDATE ") {
		t.Fatal("032 must not UPDATE relationship_reference_candidate_keys; keep the migration metadata-only")
	}
	if strings.Contains(stripped, "FROM FACT_RECORDS") {
		t.Fatal("032 must not scan fact_records")
	}
}
