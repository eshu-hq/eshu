// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"testing"
	"time"
)

// TestExactSecurityAlertConsumptionsAgreesWithMatch pins #11121's exported
// pair against MatchSecurityAlertConsumption: the same ambiguity bit, and
// SelectSecurityAlertConsumption over the exact candidates returns the same
// exact row, for one-repository, two-repository and stale-only inputs.
func TestExactSecurityAlertConsumptionsAgreesWithMatch(t *testing.T) {
	t.Parallel()
	updated := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	alert := ProviderSecurityAlert{updatedAtTime: updated}
	alert.RepositoryID, alert.RepositoryName, alert.PackageID, alert.ManifestPath = "repository:r_a", "a", "npm://registry.npmjs.org/x", "package-lock.json"
	row := func(id, repo, path string, at time.Time) SecurityAlertConsumption {
		return SecurityAlertConsumption{FactID: id, RepositoryID: repo, PackageID: alert.PackageID, RelativePath: path, ObservedAt: at}
	}
	later := updated.Add(time.Hour)
	for name, rows := range map[string][]SecurityAlertConsumption{
		"two versions one repository":  {row("b", "repository:r_a", "package-lock.json", later), row("a", "repository:r_a", "package-lock.json", later)},
		"exact rows span repositories": {row("a", "repository:r_a", "package-lock.json", later), {FactID: "c", RepositoryName: "a", PackageID: alert.PackageID, RelativePath: "package-lock.json"}},
		"stale only":                   {row("s", "repository:r_a", "other/package-lock.json", later)},
		"none":                         nil,
	} {
		exact, _, matchAmbiguous := MatchSecurityAlertConsumption(alert, rows)
		candidates, ambiguous := ExactSecurityAlertConsumptions(alert, rows)
		if ambiguous != matchAmbiguous {
			t.Fatalf("%s: ambiguous = %v, want %v", name, ambiguous, matchAmbiguous)
		}
		if name == "exact rows span repositories" && !ambiguous {
			t.Fatalf("%s: ambiguous = false, want true", name)
		}
		selected, _ := SelectSecurityAlertConsumption(candidates)
		if selected.FactID != exact.FactID {
			t.Fatalf("%s: selected %q, want %q", name, selected.FactID, exact.FactID)
		}
	}
}

// TestSecurityAlertSupportsKeyMatches pins the scoped drain's key rule: a
// support payload passes on the filter's packages (when the filter names any)
// and one of its CVE or advisory identifiers. The repository is not checked:
// the repository arm implies it, so both spellings of a name-divergent
// repository pass here and only the arm's scope excludes the divergent one.
func TestSecurityAlertSupportsKeyMatches(t *testing.T) {
	t.Parallel()

	filter := SecurityAlertReconciliationFactFilter{
		RepositoryIDs: []string{"acme/app"},
		PackageIDs:    []string{"pkg:npm/hot"},
		CVEIDs:        []string{"CVE-1"},
		GHSAIDs:       []string{"GHSA-1"},
	}
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{"package and cve", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}, true},
		{"package and advisory", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "advisory_id": "GHSA-1"}, true},
		{"wrong package", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/other", "cve_id": "CVE-1"}, false},
		{"wrong identifiers", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-2"}, false},
		{"blank package never equals a cleaned key", map[string]any{"repository_id": "acme/app", "package_id": "", "cve_id": "CVE-1"}, false},
		{"other repository still passes: the arm implies it", map[string]any{"repository_id": "other/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SecurityAlertSupportsKeyMatches(filter, tc.payload); got != tc.want {
				t.Fatalf("SecurityAlertSupportsKeyMatches(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
	if got := SecurityAlertSupportsKeyMatches(
		SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}},
		map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"},
	); got {
		t.Fatal("package-only payload passes a repos-only filter: with no keys the predicate must keep nothing")
	}
}
