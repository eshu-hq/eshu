// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
)

func recentWarningsAcrossLocators(locators int) []tfstate.LocatorWarning {
	base := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	rows := make([]tfstate.LocatorWarning, 0, locators)
	for i := 0; i < locators; i++ {
		rows = append(rows, tfstate.LocatorWarning{
			SafeLocatorHash: fmt.Sprintf("hash-%05d", i),
			BackendKind:     "s3",
			WarningKind:     "state_in_vcs",
			Reason:          "state_in_vcs",
			// Locator i is i seconds old, so the newest rows have the lowest index.
			ObservedAt: base.Add(-time.Duration(i) * time.Second),
		})
	}
	return rows
}

// TestBuildReportBoundsTerraformStateRecentWarningsGlobally proves the
// per-locator SQL cap is not the only bound: total recent_warnings is capped,
// the newest rows survive in stable locator order, and the cut is flagged.
func TestBuildReportBoundsTerraformStateRecentWarningsGlobally(t *testing.T) {
	t.Parallel()

	const extra = 40
	report := status.BuildReport(status.RawSnapshot{
		AsOf:                         time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC),
		TerraformStateRecentWarnings: recentWarningsAcrossLocators(tfstate.MaxRecentWarningsTotal + extra),
	}, status.DefaultOptions())

	rows := report.TerraformState.RecentWarnings
	if len(rows) != tfstate.MaxRecentWarningsTotal {
		t.Fatalf("len(RecentWarnings) = %d, want %d", len(rows), tfstate.MaxRecentWarningsTotal)
	}
	if !report.TerraformState.RecentWarningsTruncated {
		t.Fatal("RecentWarningsTruncated = false, want true when rows were dropped")
	}
	if rows[0].SafeLocatorHash != "hash-00000" ||
		rows[len(rows)-1].SafeLocatorHash != fmt.Sprintf("hash-%05d", tfstate.MaxRecentWarningsTotal-1) {
		t.Fatalf("kept rows = %s..%s, want the newest rows in locator order",
			rows[0].SafeLocatorHash, rows[len(rows)-1].SafeLocatorHash)
	}
	total := 0
	for _, summary := range report.TerraformState.WarningSummary {
		total += summary.Count
	}
	if total != tfstate.MaxRecentWarningsTotal {
		t.Fatalf("WarningSummary counts sum to %d, want %d (derived from the bounded rows)", total, tfstate.MaxRecentWarningsTotal)
	}
}

// TestBuildReportTerraformStateRecentWarningsAtTheCapIsNotTruncated pins that
// exactly the cap keeps every row and does not flag truncation.
func TestBuildReportTerraformStateRecentWarningsAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf:                         time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC),
		TerraformStateRecentWarnings: recentWarningsAcrossLocators(tfstate.MaxRecentWarningsTotal),
	}, status.DefaultOptions())
	if got := len(report.TerraformState.RecentWarnings); got != tfstate.MaxRecentWarningsTotal {
		t.Fatalf("len(RecentWarnings) = %d, want %d", got, tfstate.MaxRecentWarningsTotal)
	}
	if report.TerraformState.RecentWarningsTruncated {
		t.Fatal("RecentWarningsTruncated = true at the cap, want false")
	}
}
