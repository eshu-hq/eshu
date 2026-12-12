// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import "testing"

// TestSupportsListOracleDistinctRepositoryAndPackageTotals pins the
// distinct non-empty totals hermetically in a non-live file so the
// readiness generator does not enroll it as a live-postgres-readiness
// proof. The live corpus derives every finding from a distinct repository
// and package, so without this case a non-distinct count
// (COUNT(NULLIF(...))), a distinct count that still counts empty ids
// (COUNT(DISTINCT repository_id)), a plain row count (COUNT(*)), or an
// aliased count (AffectedPackages = len(repositories)) would agree with
// the oracle on every live case. Here 5 findings span 2 distinct
// non-empty repositories, 3 distinct non-empty packages, and 1 row with
// empty ids, so every one of those mutant shapes disagrees with the
// expected totals (2 repositories, 3 packages) while the
// COUNT(DISTINCT NULLIF(...)) shape agrees.
func TestSupportsListOracleDistinctRepositoryAndPackageTotals(t *testing.T) {
	t.Parallel()
	rows := []FindingRow{
		{RepositoryID: "repository:shared", PackageID: "pkg:shared", Status: "affected_exact"},
		{RepositoryID: "repository:shared", PackageID: "pkg:second", Status: "affected_exact"},
		{RepositoryID: "repository:other", PackageID: "pkg:shared", Status: "affected_derived"},
		{RepositoryID: "repository:other", PackageID: "pkg:third", Status: "affected_derived"},
		{RepositoryID: "", PackageID: "", Status: "affected_exact"},
	}
	count, _ := supportsListOracle(rows)
	if count.TotalFindings != 5 {
		t.Fatalf("TotalFindings = %d, want 5", count.TotalFindings)
	}
	if count.AffectedRepositories != 2 {
		t.Fatalf("AffectedRepositories = %d, want 2 distinct non-empty repositories", count.AffectedRepositories)
	}
	if count.AffectedPackages != 3 {
		t.Fatalf("AffectedPackages = %d, want 3 distinct non-empty packages", count.AffectedPackages)
	}
}
