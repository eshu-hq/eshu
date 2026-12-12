// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"reflect"
	"testing"
)

// TestDeriveRepositoryGroupEvidenceFromRemoteURL proves that a source repository
// with no repo_slug but a populated remote_url groups by the org/owner segment of
// the remote, rather than collapsing into the missing-evidence bucket (issue #3393).
func TestDeriveRepositoryGroupEvidenceFromRemoteURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		repo       map[string]any
		wantKey    string
		wantSource string
		wantKind   string
	}{
		{
			name: "https remote without slug groups by org",
			repo: map[string]any{
				"remote_url":    "https://github.com/acme-corp/widget-service",
				"is_dependency": false,
			},
			wantKey:    "Acme Corp",
			wantSource: repositoryGroupSourceRemoteOwner,
			wantKind:   "source",
		},
		{
			name: "ssh remote without slug groups by org",
			repo: map[string]any{
				"remote_url":    "git@example.org:platform-team/billing.git",
				"is_dependency": false,
			},
			wantKey:    "Platform Team",
			wantSource: repositoryGroupSourceRemoteOwner,
			wantKind:   "source",
		},
		{
			name: "repo_slug still wins over remote_url",
			repo: map[string]any{
				"repo_slug":     "preferred/leaf",
				"remote_url":    "https://github.com/other-org/leaf",
				"is_dependency": false,
			},
			wantKey:    "Preferred",
			wantSource: repositoryGroupSourceSlugNamespace,
			wantKind:   "source",
		},
		{
			name: "dependency flag still wins",
			repo: map[string]any{
				"remote_url":    "https://github.com/acme-corp/widget-service",
				"is_dependency": true,
			},
			wantKey:    "Dependencies",
			wantSource: repositoryGroupSourceDependencyFlag,
			wantKind:   "dependency",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := deriveRepositoryGroupEvidence(tc.repo)
			if got.Key != tc.wantKey {
				t.Errorf("Key = %q, want %q", got.Key, tc.wantKey)
			}
			if got.Source != tc.wantSource {
				t.Errorf("Source = %q, want %q", got.Source, tc.wantSource)
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.Truth != repositoryGroupTruthDerived {
				t.Errorf("Truth = %q, want %q", got.Truth, repositoryGroupTruthDerived)
			}
		})
	}
}

// TestDeriveRepositoryGroupEvidenceStillMissingWithoutEvidence proves a source
// repository with neither repo_slug nor remote_url stays in the honest
// missing-evidence bucket so the empty state is not faked.
func TestDeriveRepositoryGroupEvidenceStillMissingWithoutEvidence(t *testing.T) {
	t.Parallel()

	got := deriveRepositoryGroupEvidence(map[string]any{
		"name":          "local-only",
		"is_dependency": false,
	})
	if got.Source != repositoryGroupSourceMissing {
		t.Errorf("Source = %q, want %q", got.Source, repositoryGroupSourceMissing)
	}
	if got.Truth != repositoryGroupTruthMissing {
		t.Errorf("Truth = %q, want %q", got.Truth, repositoryGroupTruthMissing)
	}
	if got.Key != "" {
		t.Errorf("Key = %q, want empty", got.Key)
	}
}

// TestRepositoryRemoteOwner covers org/owner extraction across remote shapes.
func TestRepositoryRemoteOwner(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"https://github.com/acme-corp/widget":    "acme-corp",
		"git@github.com:acme-corp/widget.git":    "acme-corp",
		"ssh://git@example.org/team/repo":        "team",
		"https://gitlab.com/group/sub/deep-repo": "group",
		"":                                       "",
		"not-a-url":                              "",
		"https://github.com/single":              "",
	}
	for remote, want := range cases {
		if got := repositoryRemoteOwner(remote); got != want {
			t.Errorf("repositoryRemoteOwner(%q) = %q, want %q", remote, got, want)
		}
	}
}

// TestRepositoryRoleClassification proves the role precedence (#12678): any
// workload makes a service; otherwise infrastructure families make iac;
// otherwise being depended on makes a library; otherwise repository.
func TestRepositoryRoleClassification(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		workloads    int
		families     []string
		isDependency bool
		want         string
	}{
		{"workload wins over infra and dependency", 1, []string{"terraform"}, true, repositoryRoleService},
		{"infra without workloads", 0, []string{"helm"}, true, repositoryRoleIaC},
		{"depended on without workloads or infra", 0, nil, true, repositoryRoleLibrary},
		{"no evidence", 0, []string{}, false, repositoryRoleRepository},
	}
	for _, tc := range cases {
		if got := repositoryRole(tc.workloads, tc.families, tc.isDependency); got != tc.want {
			t.Errorf("%s: role = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestApplyRepositoryRoleSummaryShapesFields proves platforms and
// infra_families are sorted, deduplicated, free of empty strings, disjoint
// (a family already named as a platform is dropped), and always non-nil.
func TestApplyRepositoryRoleSummaryShapesFields(t *testing.T) {
	t.Parallel()

	summary := repositoryRoleSummary{
		workloadCounts: map[string]int{"repository:svc": 2},
		platforms:      map[string][]string{"repository:svc": {"kubernetes", "", "ecs", "kubernetes"}},
		entityTypes: map[string][]string{
			"repository:svc": {"K8sResource", "HelmChart", "HelmValues", "UnknownType"},
			"repository:iac": {"TerraformResource", "TerraformModule", "CloudFormationResource"},
		},
	}
	svc := map[string]any{"id": "repository:svc"}
	applyRepositoryRoleSummary(svc, summary)
	if got, want := svc["platforms"], []string{"ecs", "kubernetes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc platforms = %#v, want %#v", got, want)
	}
	if got, want := svc["infra_families"], []string{"helm"}; !reflect.DeepEqual(got, want) {
		t.Errorf("svc infra_families = %#v, want %#v (kubernetes is already a platform)", got, want)
	}
	if svc["workload_count"] != 2 || svc["role"] != repositoryRoleService {
		t.Errorf("svc workload_count/role = %v/%v, want 2/service", svc["workload_count"], svc["role"])
	}

	iac := map[string]any{"id": "repository:iac", "is_dependency": true}
	applyRepositoryRoleSummary(iac, summary)
	if got, want := iac["infra_families"], []string{"cloudformation", "terraform"}; !reflect.DeepEqual(got, want) {
		t.Errorf("iac infra_families = %#v, want %#v", got, want)
	}
	if iac["role"] != repositoryRoleIaC || iac["workload_count"] != 0 {
		t.Errorf("iac role/workload_count = %v/%v, want iac/0", iac["role"], iac["workload_count"])
	}

	bare := map[string]any{"id": "repository:bare"}
	applyRepositoryRoleSummary(bare, summary)
	if got := bare["platforms"]; !reflect.DeepEqual(got, []string{}) {
		t.Errorf("bare platforms = %#v, want empty non-nil slice", got)
	}
	if got := bare["infra_families"]; !reflect.DeepEqual(got, []string{}) {
		t.Errorf("bare infra_families = %#v, want empty non-nil slice", got)
	}
	if bare["role"] != repositoryRoleRepository {
		t.Errorf("bare role = %v, want repository", bare["role"])
	}
}
