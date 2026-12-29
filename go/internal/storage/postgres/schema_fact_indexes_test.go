// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"
)

// TestFactRecordSchemaDroppedStableKeyIndex asserts that factRecordSchemaSQL
// no longer creates fact_records_stable_key_idx but still creates the
// neighboring collector_status_active_idx and active_repository_idx.
func TestFactRecordSchemaDroppedStableKeyIndex(t *testing.T) {
	t.Parallel()

	if containsSQLForTest(factRecordSchemaSQL, "fact_records_stable_key_idx") {
		t.Fatal("factRecordSchemaSQL must not contain fact_records_stable_key_idx; " +
			"remove the CREATE INDEX lines from schema_fact_records.go")
	}

	// Neighbor indexes must still be present.
	for _, want := range []string{
		"fact_records_collector_status_active_idx",
		"fact_records_active_repository_idx",
	} {
		if !containsSQLForTest(factRecordSchemaSQL, want) {
			t.Fatalf("factRecordSchemaSQL missing neighbor index %q", want)
		}
	}
}
