// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"
)

// TestCensusClassifiesSupplyChainReadModels proves the four migration 497
// read models (#12257) retire through the scope FK cascade at phase 3.
func TestCensusClassifiesSupplyChainReadModels(t *testing.T) {
	t.Parallel()

	for _, table := range []string{
		"sbom_components_current",
		"security_scanning_alerts_current",
		"cicd_runs_current",
		"cicd_deployments_current",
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
		if !strings.Contains(entry.Reason, "497_supply_chain_read_models.sql") {
			t.Fatalf("%s reason %q does not cite migration 497", table, entry.Reason)
		}
	}

	cov, ok := RetireTableDispositionFor("security_scanning_alert_coverage_current")
	if !ok {
		t.Fatal("security_scanning_alert_coverage_current missing from RetireTableDispositions")
	}
	if cov.Disposition != "3" || len(cov.RemoveSteps) != 1 || cov.RemoveSteps[0] != "3" {
		t.Fatalf("security_scanning_alert_coverage_current disposition = %q steps = %v, want 3 / [3]", cov.Disposition, cov.RemoveSteps)
	}
	if len(cov.KeyColumns) != 1 || cov.KeyColumns[0] != "scope_id" {
		t.Fatalf("security_scanning_alert_coverage_current key columns = %v, want [scope_id]", cov.KeyColumns)
	}
	if !strings.Contains(cov.Reason, "534_security_scanning_alert_coverage_current.sql") {
		t.Fatalf("security_scanning_alert_coverage_current reason %q does not cite migration 534", cov.Reason)
	}
}
