// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"
)

// TestCensusClassifiesGoal5ReadModels proves the migration 501 and 502 read
// models (#12262) retire through the scope FK cascade at phase 3.
func TestCensusClassifiesGoal5ReadModels(t *testing.T) {
	t.Parallel()

	for table, migration := range map[string]string{
		"work_items_current":       "501_goal5_work_items_and_vault_inventory_current.sql",
		"vault_inventory_current":  "501_goal5_work_items_and_vault_inventory_current.sql",
		"gcp_iam_bindings_current": "502_goal5_gcp_iam_bindings_current.sql",
	} {
		entry, ok := RetireTableDispositionFor(table)
		if !ok {
			t.Fatalf("%s missing from RetireTableDispositions", table)
		}
		if entry.Disposition != "3" || len(entry.RemoveSteps) != 1 || entry.RemoveSteps[0] != "3" {
			t.Fatalf("%s disposition = %q steps = %v, want 3 / [3]", table, entry.Disposition, entry.RemoveSteps)
		}
		if len(entry.KeyColumns) != 1 || entry.KeyColumns[0] != "scope_id" {
			t.Fatalf("%s key columns = %v, want [scope_id]", table, entry.KeyColumns)
		}
		if !strings.Contains(entry.Reason, migration) {
			t.Fatalf("%s reason %q does not cite %s", table, entry.Reason, migration)
		}
	}
}
