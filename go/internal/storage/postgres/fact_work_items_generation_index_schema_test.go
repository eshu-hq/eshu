// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

// Boundary markers for deriving the fact_work_items arm from the shipped
// row-count constant (#10525). Twin of the markers in
// retention/generation/row_counts_10525_live_test.go, which package postgres
// cannot import: the two copies must stay identical.
const (
	retentionRowCountsFirstArmMarker = "\nSELECT candidate.generation_id, 'fact_records' AS table_name"
	retentionWorkArmMarker           = "SELECT candidate.generation_id, 'fact_work_items' AS table_name"
)

// derivedRetentionWorkArmParts splits the shipped constant into its CTE
// head and its fact_work_items arm, or reports false when either marker
// is gone. Twin of the helper in
// retention/generation/row_counts_10525_live_test.go: the two copies must
// stay identical.
func derivedRetentionWorkArmParts() (string, string, bool) {
	prefixEnd := strings.Index(generation.RowCountsQuery, retentionRowCountsFirstArmMarker)
	armStart := strings.Index(generation.RowCountsQuery, retentionWorkArmMarker)
	if prefixEnd < 0 || armStart <= prefixEnd {
		return "", "", false
	}
	rest := generation.RowCountsQuery[armStart:]
	armEnd := strings.Index(rest, "\nUNION ALL")
	if armEnd < 0 {
		return "", "", false
	}
	return generation.RowCountsQuery[:prefixEnd], rest[:armEnd], true
}

// TestRetentionWorkArmDerivedFromShippedConstant is the hermetic guard
// for the #10525 exactness differential's oracle: the derived statement
// must be built from the shipped constant itself — its CTE head a
// byte-prefix of production, its arm a byte-substring after that head —
// never a hand-copied frozen query that could drift false-green.
func TestRetentionWorkArmDerivedFromShippedConstant(t *testing.T) {
	t.Parallel()

	prefix, arm, ok := derivedRetentionWorkArmParts()
	if !ok {
		t.Fatal("derive work arm from shipped constant: markers not found")
	}
	rowCountsQuery := generation.RowCountsQuery
	if !strings.HasPrefix(rowCountsQuery, prefix) {
		t.Fatal("derived CTE head is not a byte-prefix of the shipped constant")
	}
	if !strings.Contains(rowCountsQuery[len(prefix):], arm) {
		t.Fatal("derived arm is not a byte-substring of the shipped constant after its head")
	}
	if !strings.HasPrefix(arm, retentionWorkArmMarker) {
		t.Fatalf("derived arm does not start at the work arm marker:\n%s", arm)
	}
}
