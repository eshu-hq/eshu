// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
)

func SecurityAlertPackageNameMatchesDependency(
	alert securityalert.ProviderSecurityAlert,
	dependency PackageManifestDependency,
) bool {
	for _, dependencyName := range PackageManifestDependencyNameCandidates(dependency) {
		if SecurityAlertPackageNameMatches(alert, dependencyName) {
			return true
		}
	}
	return false
}

func SecurityAlertPackageNameMatches(alert securityalert.ProviderSecurityAlert, dependencyName string) bool {
	dependencyName = packageidentity.LowerASCII(strings.TrimSpace(dependencyName))
	if dependencyName == "" {
		return false
	}
	return slices.Contains(SecurityAlertPackageNameLowerCandidates(alert), dependencyName)
}

func TestExtractSecurityAlertManifestConsumptionsPreservesOrderAndRepoMatch13244(t *testing.T) {
	t.Parallel()

	alerts := []securityalert.ProviderSecurityAlert{
		{
			SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
				ProviderAlertFactID: "alert-1",
				RepositoryID:        "security-alert:github:acme/widget",
				RepositoryName:      "widget",
				PackageID:           "npm://registry.npmjs.org/axios",
				Ecosystem:           "npm",
				PackageName:         "axios",
			},
		},
		{
			SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
				ProviderAlertFactID: "alert-2",
				RepositoryID:        "repository:r_direct",
				RepositoryName:      "",
				PackageID:           "npm://registry.npmjs.org/lodash",
				Ecosystem:           "npm",
				PackageName:         "lodash",
			},
		},
		{
			SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
				ProviderAlertFactID: "alert-3",
				RepositoryID:        "security-alert:github:acme/widget",
				RepositoryName:      "widget",
				PackageID:           "npm://registry.npmjs.org/axios",
				Ecosystem:           "npm",
				PackageName:         "axios",
			},
		},
	}

	envelopes := []facts.Envelope{
		{
			FactID:   "repo-widget",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_widget", "name": "widget"},
		},
		{
			FactID:   "dep-widget-axios",
			FactKind: load.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_widget",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
		{
			FactID:   "dep-direct-lodash",
			FactKind: load.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_direct",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "lodash",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "4.17.20"},
			},
		},
		{
			FactID:   "dep-other-axios",
			FactKind: load.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_other",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
	}

	got := ExtractSecurityAlertManifestConsumptions(alerts, envelopes)
	// dep-widget-axios matches alert-1 and alert-3; dep-direct-lodash matches alert-2; dep-other-axios matches none.
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3: %#v", len(got), got)
	}
	if got[0].FactID != "dep-widget-axios" || got[1].FactID != "dep-widget-axios" || got[2].FactID != "dep-direct-lodash" {
		t.Fatalf("unexpected consumption order: %#v", got)
	}
	if got[0].RepositoryID != "repository:r_widget" || got[2].RepositoryID != "repository:r_direct" {
		t.Fatalf("unexpected repository IDs: %#v", got)
	}
}

func TestSecurityAlertPackageNameLowerCandidates13244(t *testing.T) {
	t.Parallel()

	got := SecurityAlertPackageNameLowerCandidates(securityalert.ProviderSecurityAlert{
		SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
			PackageName: "  Axios  ",
			PackageID:   "pkg:npm/axios@1.0.0",
		},
	})
	if !slices.Equal(got, []string{"axios"}) {
		t.Fatalf("deduped candidates = %v, want [axios]", got)
	}

	gotBlankName := SecurityAlertPackageNameLowerCandidates(securityalert.ProviderSecurityAlert{
		SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
			PackageName: "",
			PackageID:   "pkg:npm/Lodash@4.17.20",
		},
	})
	if !slices.Equal(gotBlankName, []string{"lodash"}) {
		t.Fatalf("blank-name candidates = %v, want [lodash] (no empty string)", gotBlankName)
	}

	gotAllBlank := SecurityAlertPackageNameLowerCandidates(securityalert.ProviderSecurityAlert{})
	if len(gotAllBlank) != 0 {
		t.Fatalf("all-blank candidates = %v, want empty", gotAllBlank)
	}
}

func BenchmarkExtractSecurityAlertManifestConsumptions13244(b *testing.B) {
	const numRepos = 50
	const alertsPerRepo = 20
	const depsPerRepo = 20

	alerts := make([]securityalert.ProviderSecurityAlert, 0, numRepos*alertsPerRepo)
	envelopes := make([]facts.Envelope, 0, numRepos*(1+depsPerRepo))
	for r := 0; r < numRepos; r++ {
		repoName := fmt.Sprintf("service-repo-%03d", r)
		canonID := fmt.Sprintf("repository:r_%03d", r)
		envelopes = append(envelopes, facts.Envelope{
			FactID:   fmt.Sprintf("repo-%03d", r),
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": canonID, "name": repoName},
		})
		for a := 0; a < alertsPerRepo; a++ {
			pkg := fmt.Sprintf("pkg-%03d", a%20)
			alerts = append(alerts, securityalert.ProviderSecurityAlert{
				SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
					ProviderAlertFactID: fmt.Sprintf("alert-%03d-%03d", r, a),
					RepositoryID:        "security-alert:github:acme/" + repoName,
					RepositoryName:      repoName,
					PackageID:           "npm://registry.npmjs.org/" + pkg,
					Ecosystem:           "npm",
					PackageName:         pkg,
				},
			})
		}
		for d := 0; d < depsPerRepo; d++ {
			pkg := fmt.Sprintf("pkg-%03d", d%25)
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("dep-%03d-%03d", r, d),
				FactKind: load.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         canonID,
					"relative_path":   "package-lock.json",
					"entity_type":     "Variable",
					"entity_name":     pkg,
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.5.0"},
				},
			})
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got := ExtractSecurityAlertManifestConsumptions(alerts, envelopes)
		if len(got) == 0 {
			b.Fatal("expected matched consumptions")
		}
	}
}
