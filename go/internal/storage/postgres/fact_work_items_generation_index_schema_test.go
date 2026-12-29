// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

)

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
	if !strings.HasPrefix(generationRetentionRowCountsQuery, prefix) {
		t.Fatal("derived CTE head is not a byte-prefix of the shipped constant")
	}
	if !strings.Contains(generationRetentionRowCountsQuery[len(prefix):], arm) {
		t.Fatal("derived arm is not a byte-substring of the shipped constant after its head")
	}
	if !strings.HasPrefix(arm, retentionWorkArmMarker) {
		t.Fatalf("derived arm does not start at the work arm marker:\n%s", arm)
	}
}
