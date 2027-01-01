// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

const staleRuntimeServicesRepoReason = "Runtime services list declares repository dependency"

func TestRepoRelationshipTemplatesDoNotHardcodeRuntimeServicesReason(t *testing.T) {
	t.Parallel()

	singleTemplates := map[string]string{
		"CanonicalRepoDependencyUpsertCypher":                          CanonicalRepoDependencyUpsertCypher,
		"CanonicalDeploysFromRepoRelationshipUpsertCypher":             node.CanonicalDeploysFromRepoRelationshipUpsertCypher,
		"CanonicalDiscoversConfigInRepoRelationshipUpsertCypher":       node.CanonicalDiscoversConfigInRepoRelationshipUpsertCypher,
		"CanonicalProvisionsDependencyForRepoRelationshipUpsertCypher": node.CanonicalProvisionsDependencyForRepoRelationshipUpsertCypher,
		"CanonicalUsesModuleRepoRelationshipUpsertCypher":              node.CanonicalUsesModuleRepoRelationshipUpsertCypher,
		"CanonicalReadsConfigFromRepoRelationshipUpsertCypher":         node.CanonicalReadsConfigFromRepoRelationshipUpsertCypher,
	}
	for name, tmpl := range singleTemplates {
		if strings.Contains(tmpl, staleRuntimeServicesRepoReason) {
			t.Errorf("%s hardcodes misleading reason %q", name, staleRuntimeServicesRepoReason)
		}
		if !strings.Contains(tmpl, "rel.reason = $reason") {
			t.Errorf("%s does not parameterize rel.reason via $reason", name)
		}
	}

	batchTemplates := map[string]string{
		"BatchCanonicalRepoDependencyUpsertCypher":                          BatchCanonicalRepoDependencyUpsertCypher,
		"BatchCanonicalDeploysFromRepoRelationshipUpsertCypher":             node.BatchCanonicalDeploysFromRepoRelationshipUpsertCypher,
		"BatchCanonicalDiscoversConfigInRepoRelationshipUpsertCypher":       node.BatchCanonicalDiscoversConfigInRepoRelationshipUpsertCypher,
		"BatchCanonicalProvisionsDependencyForRepoRelationshipUpsertCypher": node.BatchCanonicalProvisionsDependencyForRepoRelationshipUpsertCypher,
		"BatchCanonicalUsesModuleRepoRelationshipUpsertCypher":              node.BatchCanonicalUsesModuleRepoRelationshipUpsertCypher,
		"BatchCanonicalReadsConfigFromRepoRelationshipUpsertCypher":         node.BatchCanonicalReadsConfigFromRepoRelationshipUpsertCypher,
	}
	for name, tmpl := range batchTemplates {
		if strings.Contains(tmpl, staleRuntimeServicesRepoReason) {
			t.Errorf("%s hardcodes misleading reason %q", name, staleRuntimeServicesRepoReason)
		}
		if !strings.Contains(tmpl, "rel.reason = row.reason") {
			t.Errorf("%s does not parameterize rel.reason via row.reason", name)
		}
	}
}

func TestBuildCanonicalRepoRelationshipUpsertResolvesReasonFromEvidence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		params     CanonicalRepoRelationshipParams
		wantReason string
	}{
		{
			name: "positive explicit reason overrides rationale and evidence_type",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-deploy",
				TargetRepoID:     "repo-app",
				RelationshipType: "DEPLOYS_FROM",
				EvidenceType:     "argocd_application_source",
				Reason:           "Explicit ArgoCD sync source reason",
				Rationale:        "ArgoCD Application source references the target repository",
			},
			wantReason: "Explicit ArgoCD sync source reason",
		},
		{
			name: "positive argocd rationale preserved",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-deploy",
				TargetRepoID:     "repo-app",
				RelationshipType: "DEPLOYS_FROM",
				EvidenceType:     "argocd_application_source",
				Rationale:        "ArgoCD Application source references the target repository",
			},
			wantReason: "ArgoCD Application source references the target repository",
		},
		{
			name: "positive evidence type fallback when rationale empty",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-infra",
				TargetRepoID:     "repo-mod",
				RelationshipType: "USES_MODULE",
				EvidenceType:     "terraform_module_source",
			},
			wantReason: "terraform_module_source",
		},
		{
			name: "ambiguous empty deploys_from falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "DEPLOYS_FROM",
			},
			wantReason: "Repository deploys from target repository",
		},
		{
			name: "ambiguous empty discovers_config_in falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "DISCOVERS_CONFIG_IN",
			},
			wantReason: "Repository discovers configuration in target repository",
		},
		{
			name: "ambiguous empty provisions_dependency_for falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "PROVISIONS_DEPENDENCY_FOR",
			},
			wantReason: "Repository provisions dependency for target repository",
		},
		{
			name: "ambiguous empty uses_module falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "USES_MODULE",
			},
			wantReason: "Repository uses module from target repository",
		},
		{
			name: "ambiguous empty reads_config_from falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "READS_CONFIG_FROM",
			},
			wantReason: "Repository reads configuration from target repository",
		},
		{
			name: "ambiguous empty depends_on falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "DEPENDS_ON",
			},
			wantReason: "Repository depends on target repository",
		},
		{
			name: "ambiguous unknown relationship type falls back to neutral wording",
			params: CanonicalRepoRelationshipParams{
				RepoID:           "repo-a",
				TargetRepoID:     "repo-b",
				RelationshipType: "CUSTOM_LINK",
			},
			wantReason: "Repository relationship",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stmt := BuildCanonicalRepoRelationshipUpsert(tc.params, "resolver/cross-repo")
			if strings.Contains(stmt.Cypher, staleRuntimeServicesRepoReason) {
				t.Fatalf("Cypher must not contain %q: %s", staleRuntimeServicesRepoReason, stmt.Cypher)
			}
			got, _ := stmt.Parameters["reason"].(string)
			if got != tc.wantReason {
				t.Fatalf("Parameters[reason] = %q, want %q", got, tc.wantReason)
			}
			if got == staleRuntimeServicesRepoReason {
				t.Fatalf("Parameters[reason] must not be misleading %q", got)
			}
		})
	}
}

func TestBuildCanonicalRepoDependencyUpsertResolvesReason(t *testing.T) {
	t.Parallel()

	t.Run("positive explicit reason preserved", func(t *testing.T) {
		t.Parallel()
		stmt := BuildCanonicalRepoDependencyUpsert(CanonicalRepoDependencyParams{
			RepoID:       "repo-a",
			TargetRepoID: "repo-b",
			Reason:       "Explicit dependency reason",
			Rationale:    "fallback rationale",
			EvidenceType: "code_imports",
		}, "projection/code-imports")
		if got, _ := stmt.Parameters["reason"].(string); got != "Explicit dependency reason" {
			t.Fatalf("Parameters[reason] = %q, want explicit reason", got)
		}
	})

	t.Run("positive rationale preserved", func(t *testing.T) {
		t.Parallel()
		stmt := BuildCanonicalRepoDependencyUpsert(CanonicalRepoDependencyParams{
			RepoID:       "repo-a",
			TargetRepoID: "repo-b",
			EvidenceType: "code_imports",
			Rationale:    "Consumer repository imports 2 external package(s) owned by target repository",
		}, "projection/code-imports")
		if got, _ := stmt.Parameters["reason"].(string); got != "Consumer repository imports 2 external package(s) owned by target repository" {
			t.Fatalf("Parameters[reason] = %q, want rationale", got)
		}
	})

	t.Run("evidence type fallback when rationale empty", func(t *testing.T) {
		t.Parallel()
		stmt := BuildCanonicalRepoDependencyUpsert(CanonicalRepoDependencyParams{
			RepoID:       "repo-a",
			TargetRepoID: "repo-b",
			EvidenceType: "docker_compose_depends_on",
		}, "finalization/workloads")
		if got, _ := stmt.Parameters["reason"].(string); got != "docker_compose_depends_on" {
			t.Fatalf("Parameters[reason] = %q, want docker_compose_depends_on", got)
		}
	})

	t.Run("ambiguous empty fields fall back to neutral wording", func(t *testing.T) {
		t.Parallel()
		stmt := BuildCanonicalRepoDependencyUpsert(CanonicalRepoDependencyParams{
			RepoID:       "repo-a",
			TargetRepoID: "repo-b",
		}, "resolver/cross-repo")
		got, _ := stmt.Parameters["reason"].(string)
		if got != "Repository depends on target repository" {
			t.Fatalf("Parameters[reason] = %q, want neutral wording", got)
		}
		if got == staleRuntimeServicesRepoReason {
			t.Fatalf("Parameters[reason] must not be %q", staleRuntimeServicesRepoReason)
		}
	})
}
