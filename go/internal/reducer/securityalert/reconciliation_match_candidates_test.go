// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"testing"
	"time"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
)

// matchSecurityAlertConsumptionOracle is the test-side linear oracle for
// TestExactSecurityAlertConsumptionsAgreesWithMatch.
func matchSecurityAlertConsumptionOracle(
	alert ProviderSecurityAlert,
	consumptions []SecurityAlertConsumption,
) (SecurityAlertConsumption, SecurityAlertConsumption, bool) {
	exactCandidates, staleCandidates := securityAlertConsumptionCandidates(alert, consumptions)
	exact, exactAmbiguous := selectSecurityAlertConsumption(exactCandidates)
	stale, staleAmbiguous := selectSecurityAlertConsumption(staleCandidates)
	return exact, stale, exactAmbiguous || (exact.FactID == "" && staleAmbiguous)
}

// securityAlertImpactMatches is the test-side reference admission predicate
// verified against the indexed matcher.
func securityAlertImpactMatches(alert ProviderSecurityAlert, impact SecurityAlertImpact) bool {
	if impact.RepositoryID != alert.RepositoryID {
		return false
	}
	if !securityAlertImpactPackageMatches(alert, impact) {
		return false
	}
	return alertmatch.AdvisoryIDsMatch(
		alert.CVEIDs,
		alert.GHSAIDs,
		impact.CVEID,
		impact.AdvisoryID,
		impact.AdvisorySources,
	)
}

// TestExactSecurityAlertConsumptionsAgreesWithMatch pins #11121's exported
// pair against the linear consumption oracle: the same ambiguity bit, and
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
		exact, _, matchAmbiguous := matchSecurityAlertConsumptionOracle(alert, rows)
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

// TestSecurityAlertSupportsKeyMatchesCaseFoldsIDs pins the admission parity
// the doc comment promises: the downstream admission predicate
// (securityAlertImpactMatches) compares CVE/GHSA identifiers with
// SecurityAlertIDMatches (case-insensitive), so the scoped drain's key
// predicate must fold the same way. A case-divergent copy the admission
// would accept must survive the drain; otherwise a matched decision flips to
// unmatched/provider_only on the scoped path alone.
func TestSecurityAlertSupportsKeyMatchesCaseFoldsIDs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		filter  SecurityAlertReconciliationFactFilter
		payload map[string]any
		want    bool
	}{
		{
			"cve folds down",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, CVEIDs: []string{"CVE-2026-0001"}},
			map[string]any{"package_id": "pkg:npm/hot", "cve_id": "cve-2026-0001"},
			true,
		},
		{
			"cve folds up",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, CVEIDs: []string{"cve-2026-0002"}},
			map[string]any{"package_id": "pkg:npm/hot", "cve_id": "CVE-2026-0002"},
			true,
		},
		{
			"advisory folds down",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, GHSAIDs: []string{"GHSA-aaaa-1111"}},
			map[string]any{"package_id": "pkg:npm/hot", "advisory_id": "ghsa-aaaa-1111"},
			true,
		},
		{
			"advisory folds up",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, GHSAIDs: []string{"ghsa-bbbb-2222"}},
			map[string]any{"package_id": "pkg:npm/hot", "advisory_id": "GHSA-BBBB-2222"},
			true,
		},
		{
			"blank cve never matches",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, CVEIDs: []string{"CVE-2026-0001"}},
			map[string]any{"package_id": "pkg:npm/hot", "cve_id": ""},
			false,
		},
		{
			"blank advisory never matches",
			SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}, GHSAIDs: []string{"GHSA-aaaa-1111"}},
			map[string]any{"package_id": "pkg:npm/hot", "advisory_id": ""},
			false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SecurityAlertSupportsKeyMatches(tc.filter, tc.payload); got != tc.want {
				t.Fatalf("SecurityAlertSupportsKeyMatches(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

// TestSecurityAlertSupportsKeyMatchesCanonicalPackageAndAdvisorySources pins
// #12420: package_id comparison canonicalizes pkg: PURLs against canonical
// package URIs (with normalized ecosystem+name fallback), and combined alert
// advisory IDs (CVEIDs union GHSAIDs) cross-check impact cve_id, advisory_id,
// and provenance.advisory_sources.
func TestSecurityAlertSupportsKeyMatchesCanonicalPackageAndAdvisorySources(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		filter  SecurityAlertReconciliationFactFilter
		payload map[string]any
		want    bool
	}{
		{
			name:   "purl matches canonical npm package URI",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/lodash"}, CVEIDs: []string{"CVE-2021-23337"}},
			payload: map[string]any{
				"package_id": "npm://registry.npmjs.org/lodash",
				"cve_id":     "CVE-2021-23337",
			},
			want: true,
		},
		{
			name:   "canonical npm URI matches purl",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"npm://registry.npmjs.org/%40scope/pkg"}, GHSAIDs: []string{"GHSA-1111-2222-3333"}},
			payload: map[string]any{
				"package_id":  "pkg:npm/%40scope/pkg",
				"advisory_id": "GHSA-1111-2222-3333",
			},
			want: true,
		},
		{
			name:   "pypi normalized name matches underscore vs hyphen",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:pypi/PyYAML"}, CVEIDs: []string{"CVE-2020-14343"}},
			payload: map[string]any{
				"package_id": "pypi://pypi.org/simple/pyyaml",
				"cve_id":     "CVE-2020-14343",
			},
			want: true,
		},
		{
			name:   "ghsa alert matches nvd consolidated impact via provenance advisory_sources",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/lodash"}, GHSAIDs: []string{"GHSA-35jh-r3h4-6jhm"}},
			payload: map[string]any{
				"package_id":  "npm://registry.npmjs.org/lodash",
				"cve_id":      "CVE-2021-23337",
				"advisory_id": "CVE-2021-23337",
				"provenance": map[string]any{
					"advisory_sources": []any{
						map[string]any{"source": "nvd", "advisory_id": "CVE-2021-23337"},
						map[string]any{"source": "ghsa", "advisory_id": "GHSA-35jh-r3h4-6jhm"},
					},
				},
			},
			want: true,
		},
		{
			name:   "cve alert matches impact advisory_id when cve_id is empty",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"npm://registry.npmjs.org/lodash"}, CVEIDs: []string{"CVE-2021-23337"}},
			payload: map[string]any{
				"package_id":  "npm://registry.npmjs.org/lodash",
				"advisory_id": "CVE-2021-23337",
			},
			want: true,
		},
		{
			name:   "cross ecosystem same package name does not match",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/requests"}, CVEIDs: []string{"CVE-2023-32681"}},
			payload: map[string]any{
				"package_id": "pypi://pypi.org/simple/requests",
				"cve_id":     "CVE-2023-32681",
			},
			want: false,
		},
		{
			name:   "non-matching advisory_sources does not match",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/lodash"}, GHSAIDs: []string{"GHSA-9999-9999-9999"}},
			payload: map[string]any{
				"package_id":  "npm://registry.npmjs.org/lodash",
				"cve_id":      "CVE-2021-23337",
				"advisory_id": "CVE-2021-23337",
				"provenance": map[string]any{
					"advisory_sources": []any{
						map[string]any{"source": "ghsa", "advisory_id": "GHSA-35jh-r3h4-6jhm"},
					},
				},
			},
			want: false,
		},
		{
			name:   "typed map slice advisory_sources matches and ignores blank advisory_id entries",
			filter: SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/lodash"}, GHSAIDs: []string{"GHSA-35jh-r3h4-6jhm"}},
			payload: map[string]any{
				"package_id":  "npm://registry.npmjs.org/lodash",
				"cve_id":      "CVE-2021-23337",
				"advisory_id": "CVE-2021-23337",
				"provenance": map[string]any{
					"advisory_sources": []map[string]any{
						{"source": "nvd", "advisory_id": ""},
						{"source": "ghsa", "advisory_id": "GHSA-35jh-r3h4-6jhm"},
					},
				},
			},
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SecurityAlertSupportsKeyMatches(tc.filter, tc.payload); got != tc.want {
				t.Fatalf("SecurityAlertSupportsKeyMatches(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

// TestCanonicalSecurityAlertPackageIDAndMatching pins package ID canonicalization
// and package matching edge cases: blank strings, valid PURLs, malformed PURLs
// whose PackageIDFromPURL returns ("", nil), non-PURL URIs, opaque IDs, and
// ecosystem+name / custom-registry fallbacks.
func TestCanonicalSecurityAlertPackageIDAndMatching(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "", want: ""},
		{raw: "   ", want: ""},
		{raw: "pkg:npm/lodash", want: "npm://registry.npmjs.org/lodash"},
		{raw: "  pkg:npm/%40scope/pkg  ", want: "npm://registry.npmjs.org/@scope/pkg"},
		{raw: "pkg:invalid", want: "pkg:invalid"},
		{raw: "npm://registry.npmjs.org/lodash", want: "npm://registry.npmjs.org/lodash"},
	} {
		if got := canonicalSecurityAlertPackageID(tc.raw); got != tc.want {
			t.Fatalf("canonicalSecurityAlertPackageID(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	for _, tc := range []struct {
		name  string
		left  string
		right string
		want  bool
	}{
		{name: "left blank", left: "", right: "pkg:npm/lodash", want: false},
		{name: "right blank", left: "pkg:npm/lodash", right: "", want: false},
		{name: "both blank", left: " ", right: " ", want: false},
		{name: "identical opaque id", left: "opaque-package-id", right: "opaque-package-id", want: true},
		{name: "distinct opaque ids", left: "opaque-a", right: "opaque-b", want: false},
		{name: "purl matches canonical URI", left: "pkg:npm/lodash", right: "npm://registry.npmjs.org/lodash", want: true},
		{name: "distinct custom registries with same package do not match", left: "npm://registry-a.example/foo", right: "npm://registry-b.example/foo", want: false},
		{name: "same custom registry host case-insensitive and percent-encoded matches", left: "npm://REGISTRY-A.EXAMPLE/%40scope/foo", right: "npm://registry-a.example/@scope/foo", want: true},
		{name: "custom registry does not match default public purl", left: "npm://registry-a.example/lodash", right: "pkg:npm/lodash", want: false},
		{name: "custom registry URI missing path does not match", left: "npm://registry-a.example", right: "npm://registry-a.example/foo", want: false},
		{name: "custom registry URI missing host does not match", left: "npm:///foo", right: "npm://registry-a.example/foo", want: false},
		{name: "custom registry URI empty package name does not match", left: "npm://registry-a.example/", right: "npm://registry-a.example/foo", want: false},
		{name: "different packages", left: "pkg:npm/lodash", right: "pkg:npm/semver", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := securityAlertPackageIDsMatch(tc.left, tc.right); got != tc.want {
				t.Fatalf("securityAlertPackageIDsMatch(%q, %q) = %v, want %v", tc.left, tc.right, got, tc.want)
			}
		})
	}
}

// TestSecurityAlertImpactMatchesRejectsMismatchedRepositoryAndPackage pins the
// admission predicate of matchSecurityAlertImpact: repository mismatch and
// package mismatch must both fail closed, while ecosystem+name fallback still
// matches when one side lacks a package_id.
func TestSecurityAlertImpactMatchesRejectsMismatchedRepositoryAndPackage(t *testing.T) {
	t.Parallel()

	baseAlert := ProviderSecurityAlert{
		SecurityAlertReconciliationDecision: SecurityAlertReconciliationDecision{
			RepositoryID: "repository:r_api",
			PackageID:    "pkg:npm/lodash",
			Ecosystem:    "npm",
			PackageName:  "lodash",
			CVEIDs:       []string{"CVE-2021-23337"},
		},
	}
	baseImpact := SecurityAlertImpact{
		FactID:       "impact-1",
		RepositoryID: "repository:r_api",
		PackageID:    "npm://registry.npmjs.org/lodash",
		Ecosystem:    "npm",
		PackageName:  "lodash",
		CVEID:        "CVE-2021-23337",
	}

	for _, tc := range []struct {
		name   string
		alert  ProviderSecurityAlert
		impact SecurityAlertImpact
		want   bool
	}{
		{
			name:   "exact repo package and cve match",
			alert:  baseAlert,
			impact: baseImpact,
			want:   true,
		},
		{
			name:  "different repository rejected",
			alert: baseAlert,
			impact: func() SecurityAlertImpact {
				imp := baseImpact
				imp.RepositoryID = "repository:r_other"
				return imp
			}(),
			want: false,
		},
		{
			name:  "different package in same repository rejected",
			alert: baseAlert,
			impact: func() SecurityAlertImpact {
				imp := baseImpact
				imp.PackageID = "npm://registry.npmjs.org/semver"
				imp.PackageName = "semver"
				return imp
			}(),
			want: false,
		},
		{
			name:  "impact with blank package_id and blank package_name rejected",
			alert: baseAlert,
			impact: func() SecurityAlertImpact {
				imp := baseImpact
				imp.PackageID = ""
				imp.PackageName = ""
				return imp
			}(),
			want: false,
		},
		{
			name: "alert without package_id matches impact with package_id only via ecosystem and name",
			alert: ProviderSecurityAlert{
				SecurityAlertReconciliationDecision: SecurityAlertReconciliationDecision{
					RepositoryID: "repository:r_api",
					Ecosystem:    "npm",
					PackageName:  "lodash",
					CVEIDs:       []string{"CVE-2021-23337"},
				},
			},
			impact: SecurityAlertImpact{
				FactID:       "impact-2",
				RepositoryID: "repository:r_api",
				PackageID:    "npm://registry.npmjs.org/lodash",
				CVEID:        "CVE-2021-23337",
			},
			want: true,
		},
		{
			name:  "alert with package_id matches impact with ecosystem and name only",
			alert: baseAlert,
			impact: SecurityAlertImpact{
				FactID:       "impact-3",
				RepositoryID: "repository:r_api",
				Ecosystem:    "npm",
				PackageName:  "lodash",
				CVEID:        "CVE-2021-23337",
			},
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := securityAlertImpactMatches(tc.alert, tc.impact); got != tc.want {
				t.Fatalf("securityAlertImpactMatches() = %v, want %v", got, tc.want)
			}
		})
	}
}
