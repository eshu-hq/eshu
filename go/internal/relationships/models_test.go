// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"
)

func TestEntityIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		entityID string
		repoID   string
		want     string
	}{
		{
			name:     "entity ID takes precedence",
			entityID: "platform:aws:eks:us-east-1:prod",
			repoID:   "repo-123",
			want:     "platform:aws:eks:us-east-1:prod",
		},
		{
			name:     "falls back to repo ID",
			entityID: "",
			repoID:   "repo-456",
			want:     "repo-456",
		},
		{
			name:     "both empty returns empty",
			entityID: "",
			repoID:   "",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := entityIdentity(tt.entityID, tt.repoID)
			if got != tt.want {
				t.Errorf("entityIdentity(%q, %q) = %q, want %q",
					tt.entityID, tt.repoID, got, tt.want)
			}
		})
	}
}

func TestResolvedRelationshipIDIsDeterministic(t *testing.T) {
	t.Parallel()

	relationship := ResolvedRelationship{
		SourceEntityID:   "repo-service",
		TargetEntityID:   "repo-config",
		RelationshipType: RelDeploysFrom,
	}

	got := ResolvedRelationshipID("gen-1", relationship)
	if got == "" {
		t.Fatal("ResolvedRelationshipID() = empty, want stable id")
	}
	if again := ResolvedRelationshipID("gen-1", relationship); again != got {
		t.Fatalf("ResolvedRelationshipID() = %q then %q, want deterministic value", got, again)
	}
	if changed := ResolvedRelationshipID("gen-2", relationship); changed == got {
		t.Fatalf("ResolvedRelationshipID() did not include generation: %q", changed)
	}
}

func TestEvidenceKindConstants(t *testing.T) {
	t.Parallel()

	// Verify key constants have expected string values.
	checks := map[EvidenceKind]string{
		EvidenceKindTerraformAppRepo:                     "TERRAFORM_APP_REPO",
		EvidenceKindTerraformModuleSource:                "TERRAFORM_MODULE_SOURCE",
		EvidenceKindTerragruntDependencyConfigPath:       "TERRAGRUNT_DEPENDENCY_CONFIG_PATH",
		EvidenceKindHelmChart:                            "HELM_CHART_REFERENCE",
		EvidenceKindArgoCDAppSource:                      "ARGOCD_APPLICATION_SOURCE",
		EvidenceKindArgoCDApplicationSetTemplateSource:   "ARGOCD_APPLICATIONSET_TEMPLATE_SOURCE",
		EvidenceKindJenkinsSharedLibrary:                 "JENKINS_SHARED_LIBRARY",
		EvidenceKindJenkinsGitHubRepository:              "JENKINS_GITHUB_REPOSITORY",
		EvidenceKindGitHubActionsWorkflowInputRepository: "GITHUB_ACTIONS_WORKFLOW_INPUT_REPOSITORY",
		EvidenceKindDockerComposeDependsOn:               "DOCKER_COMPOSE_DEPENDS_ON",
		EvidenceKindDockerfileSourceLabel:                "DOCKERFILE_SOURCE_LABEL",
		EvidenceKindKustomizeResource:                    "KUSTOMIZE_RESOURCE_REFERENCE",
		EvidenceKindKustomizeHelmChart:                   "KUSTOMIZE_HELM_CHART_REFERENCE",
		EvidenceKindKustomizeImage:                       "KUSTOMIZE_IMAGE_REFERENCE",
	}
	for kind, want := range checks {
		if string(kind) != want {
			t.Errorf("EvidenceKind %v = %q, want %q", kind, string(kind), want)
		}
	}
}

func TestRelationshipTypeConstants(t *testing.T) {
	t.Parallel()

	if string(RelDeploysFrom) != "DEPLOYS_FROM" {
		t.Errorf("RelDeploysFrom = %q", string(RelDeploysFrom))
	}
	if string(RelProvisionsDependencyFor) != "PROVISIONS_DEPENDENCY_FOR" {
		t.Errorf("RelProvisionsDependencyFor = %q", string(RelProvisionsDependencyFor))
	}
	if string(RelDependsOn) != "DEPENDS_ON" {
		t.Errorf("RelDependsOn = %q", string(RelDependsOn))
	}
}

func TestResolverOwnedRelationshipVocabulary(t *testing.T) {
	t.Parallel()

	got := []RelationshipType{
		RelDeploysFrom,
		RelDiscoversConfigIn,
		RelRunsOn,
		RelProvisionsDependencyFor,
		RelDependsOn,
		RelUsesModule,
	}
	want := map[RelationshipType]struct{}{
		RelDeploysFrom:             {},
		RelDiscoversConfigIn:       {},
		RelRunsOn:                  {},
		RelProvisionsDependencyFor: {},
		RelDependsOn:               {},
		RelUsesModule:              {},
	}

	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d", len(got), len(want))
	}

	seen := make(map[RelationshipType]struct{}, len(got))
	for _, rel := range got {
		seen[rel] = struct{}{}
	}

	for rel := range want {
		if _, ok := seen[rel]; !ok {
			t.Fatalf("missing resolver-owned relationship type %q", rel)
		}
	}

	for _, runtimeEdge := range []string{"PROVISIONS_PLATFORM", "DEFINES", "INSTANCE_OF", "DEPLOYMENT_SOURCE"} {
		for _, rel := range got {
			if string(rel) == runtimeEdge {
				t.Fatalf("runtime edge %q must not be part of the resolver-owned vocabulary", runtimeEdge)
			}
		}
	}
}

func TestResolutionSourceConstants(t *testing.T) {
	t.Parallel()

	if string(ResolutionSourceInferred) != "inferred" {
		t.Errorf("ResolutionSourceInferred = %q", string(ResolutionSourceInferred))
	}
	if string(ResolutionSourceAssertion) != "assertion" {
		t.Errorf("ResolutionSourceAssertion = %q", string(ResolutionSourceAssertion))
	}
}

// TestResolvedRelationshipIDRepoLevelCollision is the #8299 regression: two
// repo-level rows of one type in one generation must hold distinct ids, and
// each id must be a pure function of the unique-index identity so a re-run
// that shifts slice ordinals cannot reuse another identity's id.
func TestResolvedRelationshipIDRepoLevelCollision(t *testing.T) {
	t.Parallel()

	rowA := ResolvedRelationship{
		SourceRepoID:     "repo-a",
		TargetRepoID:     "repo-b",
		RelationshipType: RelDeploysFrom,
	}
	rowB := ResolvedRelationship{
		SourceRepoID:     "repo-c",
		TargetRepoID:     "repo-d",
		RelationshipType: RelDeploysFrom,
	}

	// Different identities: ids must differ.
	idA := ResolvedRelationshipID("gen-1", rowA)
	idB := ResolvedRelationshipID("gen-1", rowB)
	if idA == "" || idB == "" {
		t.Fatal("ResolvedRelationshipID() = empty, want stable id")
	}
	if idA == idB {
		t.Fatalf("collision: distinct repo identities share resolved_id %q", idA)
	}

	// Same identity recomputed (as a re-run with shifted ordinals would):
	// the id must be stable because there is no ordinal input.
	if again := ResolvedRelationshipID("gen-1", rowA); again != idA {
		t.Fatalf("identity drift: rowA = %q then %q, want stable id", idA, again)
	}
	if again := ResolvedRelationshipID("gen-1", rowB); again != idB {
		t.Fatalf("identity drift: rowB = %q then %q, want stable id", idB, again)
	}
}

// BenchmarkResolvedRelationshipID bounds the per-row digest cost of the
// #8299 identity digest.
func BenchmarkResolvedRelationshipID(b *testing.B) {
	row := ResolvedRelationship{
		SourceRepoID:     "repo-a",
		TargetRepoID:     "repo-b",
		RelationshipType: RelDeploysFrom,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ResolvedRelationshipID("gen-1", row)
	}
}

// TestResolvedRelationshipIDFallsBackToRepoIDs pins the #8299 digest inputs:
// an empty entity id falls back to the repo id, matching the COALESCE in
// resolved_relationships_identity_idx. Entity-level rows keep the entity id.
func TestResolvedRelationshipIDFallsBackToRepoIDs(t *testing.T) {
	t.Parallel()

	repoLevel := ResolvedRelationship{
		SourceRepoID:     "repo-a",
		TargetRepoID:     "repo-b",
		RelationshipType: RelDeploysFrom,
	}
	entityLevel := ResolvedRelationship{
		SourceRepoID:     "repo-a",
		TargetRepoID:     "repo-b",
		SourceEntityID:   "repo-a",
		TargetEntityID:   "repo-b",
		RelationshipType: RelDeploysFrom,
	}
	otherRepo := ResolvedRelationship{
		SourceRepoID:     "repo-c",
		TargetRepoID:     "repo-d",
		RelationshipType: RelDeploysFrom,
	}

	repoID := ResolvedRelationshipID("gen-1", repoLevel)
	entityID := ResolvedRelationshipID("gen-1", entityLevel)
	if repoID != entityID {
		t.Fatalf("repo fallback mismatch: repo-level %q != entity-level %q for the same identity", repoID, entityID)
	}
	if other := ResolvedRelationshipID("gen-1", otherRepo); other == repoID {
		t.Fatalf("collision: distinct repo identities share resolved_id %q", repoID)
	}
}
