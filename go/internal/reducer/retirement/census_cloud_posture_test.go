// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"
)

func TestCensusClassifiesCloudPostureReadModels(t *testing.T) {
	t.Parallel()

	for _, table := range []string{
		"cloud_vulnerability_posture_current",
		"cloud_vulnerability_snapshots",
		"cloud_vulnerability_findings",
		"cloud_trusted_advisor_checks_current",
		"cloud_trusted_advisor_resources_current",
		"cloud_account_metadata_current",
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
		if !strings.Contains(entry.Reason, "482_cloud_vulnerability_posture_read_models.sql") {
			t.Fatalf("%s reason %q does not cite migration 482", table, entry.Reason)
		}
	}
}
