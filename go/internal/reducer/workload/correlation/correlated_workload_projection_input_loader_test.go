// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestCorrelatedWorkloadName(t *testing.T) {
	t.Parallel()

	candidate := workload.WorkloadCandidate{
		RepoID:       "repo-sample-service",
		RepoName:     "sample-service-api",
		WorkloadName: "sample-service-api",
	}

	testCases := []struct {
		name      string
		evaluated correlationmodel.Candidate
		want      string
	}{
		{
			name: "uses admitted scoped unit key",
			evaluated: correlationmodel.Candidate{
				CorrelationKey: "repo-sample-service:sample-service-api",
			},
			want: "sample-service-api",
		},
		{
			name: "falls back for foreign correlation key",
			evaluated: correlationmodel.Candidate{
				CorrelationKey: "repo-other:remote",
			},
			want: "sample-service-api",
		},
		{
			name: "falls back for empty scoped suffix",
			evaluated: correlationmodel.Candidate{
				CorrelationKey: "repo-sample-service:",
			},
			want: "sample-service-api",
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := correlatedWorkloadName(candidate, tc.evaluated); got != tc.want {
				t.Fatalf("correlatedWorkloadName(...) = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderRejectsDockerfileOnlyCandidate(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &stubFactLoader{
			envelopes: []facts.Envelope{
				{
					FactID:   "fact-repo-1",
					ScopeID:  "scope-service",
					FactKind: "repository",
					Payload: map[string]any{
						"graph_id": "repo-service",
						"name":     "service-repo",
					},
					ObservedAt: now,
				},
				{
					FactID:   "fact-file-1",
					ScopeID:  "scope-service",
					FactKind: "file",
					Payload: map[string]any{
						"repo_id":       "repo-service",
						"language":      "dockerfile",
						"relative_path": "Dockerfile",
						"parsed_file_data": map[string]any{
							"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
						},
					},
					ObservedAt: now,
				},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-correlation-1",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("len(candidates) = %d, want 0 for Dockerfile-only evidence", len(candidates))
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderAdmitsResolvedDeploymentEvidence(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &stubFactLoader{
			envelopes: []facts.Envelope{
				{
					FactID:   "fact-repo-1",
					ScopeID:  "scope-service",
					FactKind: "repository",
					Payload: map[string]any{
						"graph_id": "repo-service",
						"name":     "service-repo",
					},
					ObservedAt: now,
				},
				{
					FactID:   "fact-file-1",
					ScopeID:  "scope-service",
					FactKind: "file",
					Payload: map[string]any{
						"repo_id":       "repo-service",
						"language":      "dockerfile",
						"relative_path": "docker/api.Dockerfile",
						"parsed_file_data": map[string]any{
							"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
						},
					},
					ObservedAt: now,
				},
			},
		},
		ResolvedLoader: &stubResolvedRelationshipLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-payments",
					TargetRepoID:     "repo-service",
					RelationshipType: relationships.RelDeploysFrom,
					Confidence:       0.96,
					Details: map[string]any{
						"evidence_kinds": []any{string(relationships.EvidenceKindKustomizeResource)},
					},
				},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-correlation-2",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := candidates[0].DeploymentRepoID, "repo-payments"; got != want {
		t.Fatalf("DeploymentRepoID = %q, want %q", got, want)
	}
	if got, want := candidates[0].WorkloadName, "api"; got != want {
		t.Fatalf("WorkloadName = %q, want %q", got, want)
	}
	if got, want := candidates[0].Confidence, 0.96; got != want {
		t.Fatalf("Confidence = %v, want %v", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderCollapsesDockerSupportVariantsToRepoService(
	t *testing.T,
) {
	t.Parallel()

	now := time.Now().UTC()
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &stubFactLoader{
			envelopes: []facts.Envelope{
				{
					FactID:   "fact-repo-1",
					ScopeID:  "scope-service",
					FactKind: "repository",
					Payload: map[string]any{
						"graph_id": "repo-sample-service",
						"name":     "sample-service-api",
					},
					ObservedAt: now,
				},
				{
					FactID:   "fact-file-remote",
					ScopeID:  "scope-service",
					FactKind: "file",
					Payload: map[string]any{
						"repo_id":       "repo-sample-service",
						"language":      "dockerfile",
						"relative_path": "docker/remote/Dockerfile",
						"parsed_file_data": map[string]any{
							"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
						},
					},
					ObservedAt: now,
				},
				{
					FactID:   "fact-file-local",
					ScopeID:  "scope-service",
					FactKind: "file",
					Payload: map[string]any{
						"repo_id":       "repo-sample-service",
						"language":      "dockerfile",
						"relative_path": "docker/local/Dockerfile",
						"parsed_file_data": map[string]any{
							"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
						},
					},
					ObservedAt: now,
				},
				{
					FactID:   "fact-file-jenkins",
					ScopeID:  "scope-service",
					FactKind: "file",
					Payload: map[string]any{
						"repo_id":       "repo-sample-service",
						"language":      "groovy",
						"relative_path": "Jenkinsfile",
						"parsed_file_data": map[string]any{
							"jenkins_pipeline_calls": []any{"pipelinePM2"},
						},
					},
					ObservedAt: now,
				},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-correlation-sample-service",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-sample-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if got, want := len(candidates), 1; got != want {
		t.Fatalf("len(candidates) = %d, want %d", got, want)
	}
	if got, want := candidates[0].WorkloadName, "sample-service-api"; got != want {
		t.Fatalf("WorkloadName = %q, want %q", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderEnrichesDeploymentRepoEnvironments(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()

	// Source repo: has a K8s Deployment (passes admission at 0.98 confidence)
	// but no overlay directories → no environments from source facts.
	sourceEnvelopes := []facts.Envelope{
		{
			FactID: "fact-repo", ScopeID: "scope-app", FactKind: "repository",
			Payload:    map[string]any{"graph_id": "repo-app", "name": "my-service"},
			ObservedAt: now,
		},
		{
			FactID: "fact-file-k8s", ScopeID: "scope-app", FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-app", "language": "yaml",
				"relative_path": "k8s/deployment.yaml",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{"kind": "Deployment", "namespace": ""},
					},
				},
			},
			ObservedAt: now,
		},
	}

	// Deployment repo: has overlay environments in overlays/ directories.
	deployEnvelopes := []facts.Envelope{
		{
			FactID: "fact-deploy-repo", ScopeID: "scope-deploy", FactKind: "repository",
			Payload:    map[string]any{"graph_id": "repo-deploy", "name": "helm-charts"},
			ObservedAt: now,
		},
		{
			FactID: "fact-deploy-overlay-qa", ScopeID: "scope-deploy", FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-deploy", "language": "yaml",
				"relative_path":    "apps/my-service/overlays/qa/kustomization.yaml",
				"parsed_file_data": map[string]any{},
			},
			ObservedAt: now,
		},
		{
			FactID: "fact-deploy-overlay-prod", ScopeID: "scope-deploy", FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-deploy", "language": "yaml",
				"relative_path":    "apps/my-service/overlays/production/kustomization.yaml",
				"parsed_file_data": map[string]any{},
			},
			ObservedAt: now,
		},
	}

	factLoader := &scopedFactLoader{
		envelopesByScope: map[string][]facts.Envelope{
			"scope-app":    sourceEnvelopes,
			"scope-deploy": deployEnvelopes,
		},
	}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: factLoader,
		ResolvedLoader: &stubResolvedRelationshipLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-deploy",
					TargetRepoID:     "repo-app",
					RelationshipType: relationships.RelDeploysFrom,
					Confidence:       0.96,
					Details: map[string]any{
						"evidence_kinds": []any{string(relationships.EvidenceKindKustomizeResource)},
					},
				},
			},
		},
		ScopeResolver: &stubScopeResolver{
			generations: map[string]workload.RepoScopeIdentity{
				"repo-deploy": {ScopeID: "scope-deploy", GenerationID: "gen-deploy-1"},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-cross-repo-env",
		ScopeID:         "scope-app",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "replay after cross-repo resolution",
		EntityKeys:      []string{"repo-app"},
		RelatedScopeIDs: []string{"scope-app"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, deploymentEnvs, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}

	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := candidates[0].DeploymentRepoID, "repo-deploy"; got != want {
		t.Fatalf("DeploymentRepoID = %q, want %q", got, want)
	}

	// Critical assertion: deployment repo overlay environments must be populated.
	envs := deploymentEnvs["repo-deploy"]
	if len(envs) != 2 {
		t.Fatalf("deploymentEnvs[repo-deploy] = %v, want 2 environments (prod, qa)", envs)
	}
	if envs[0] != "prod" || envs[1] != "qa" {
		t.Fatalf("deploymentEnvs[repo-deploy] = %v, want [prod qa]", envs)
	}
	if got, want := factLoader.kindCalls[0].scopeID, "scope-app"; got != want {
		t.Fatalf("kindCalls[0].scopeID = %q, want %q", got, want)
	}
	if got, want := strings.Join(factLoader.kindCalls[0].kinds, ","), "repository,file"; got != want {
		t.Fatalf("kindCalls[0].kinds = %q, want %q", got, want)
	}
	if got, want := factLoader.kindCalls[1].scopeID, "scope-deploy"; got != want {
		t.Fatalf("kindCalls[1].scopeID = %q, want %q", got, want)
	}
	if got, want := strings.Join(factLoader.kindCalls[1].kinds, ","), "file"; got != want {
		t.Fatalf("kindCalls[1].kinds = %q, want %q", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderEnrichesProvisioningRepoEnvironments(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	platformEvidenceKind := family.TerraformPlatformEvidenceKind("ecs", "cluster")

	sourceEnvelopes := []facts.Envelope{
		{
			FactID:     "fact-repo",
			ScopeID:    "scope-app",
			FactKind:   "repository",
			Payload:    map[string]any{"graph_id": "repo-app", "name": "my-service"},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-runtime",
			ScopeID:  "scope-app",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-app",
				"language":      "dockerfile",
				"relative_path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
				},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-workflow",
			ScopeID:  "scope-app",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-app",
				"language":      "yaml",
				"relative_path": ".github/workflows/build.yaml",
				"parsed_file_data": map[string]any{
					"artifact_type": "github_actions_workflow",
				},
			},
			ObservedAt: now,
		},
	}
	infraEnvelopes := []facts.Envelope{
		{
			FactID:     "fact-infra-repo",
			ScopeID:    "scope-infra",
			FactKind:   "repository",
			Payload:    map[string]any{"graph_id": "repo-infra", "name": "runtime-infra"},
			ObservedAt: now,
		},
		{
			FactID:   "fact-infra-env",
			ScopeID:  "scope-infra",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-infra",
				"language":         "hcl",
				"relative_path":    "environments/prod/terraform.tfvars",
				"parsed_file_data": map[string]any{},
			},
			ObservedAt: now,
		},
	}

	factLoader := &scopedFactLoader{
		envelopesByScope: map[string][]facts.Envelope{
			"scope-app":   sourceEnvelopes,
			"scope-infra": infraEnvelopes,
		},
	}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: factLoader,
		ResolvedLoader: &stubResolvedRelationshipLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-deploy",
					TargetRepoID:     "repo-app",
					RelationshipType: relationships.RelDeploysFrom,
					Confidence:       0.96,
					Details: map[string]any{
						"evidence_kinds": []any{string(relationships.EvidenceKindKustomizeResource)},
					},
				},
				{
					SourceRepoID:     "repo-infra",
					TargetRepoID:     "repo-app",
					RelationshipType: relationships.RelProvisionsDependencyFor,
					Confidence:       0.94,
					Details: map[string]any{
						"evidence_kinds": []any{platformEvidenceKind},
					},
				},
			},
		},
		ScopeResolver: &stubScopeResolver{
			generations: map[string]workload.RepoScopeIdentity{
				"repo-infra": {ScopeID: "scope-infra", GenerationID: "gen-infra-1"},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-provisioning-env",
		ScopeID:         "scope-app",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-app"},
		RelatedScopeIDs: []string{"scope-app"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, deploymentEnvs, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := candidates[0].ProvisioningRepoIDs, []string{"repo-infra"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("ProvisioningRepoIDs = %v, want %v", got, want)
	}
	if got := candidates[0].ProvisioningEvidenceKinds["repo-infra"]; len(got) != 1 || got[0] != platformEvidenceKind {
		t.Fatalf("ProvisioningEvidenceKinds[repo-infra] = %v, want [%s]", got, platformEvidenceKind)
	}
	if got, want := deploymentEnvs["repo-infra"], []string{"prod"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("deploymentEnvs[repo-infra] = %v, want %v", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderUsesRepoScopedIncomingProvisioning(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	platformEvidenceKind := family.TerraformPlatformEvidenceKind("ecs", "service")

	sourceEnvelopes := []facts.Envelope{
		{
			FactID:     "fact-repo",
			ScopeID:    "scope-app",
			FactKind:   "repository",
			Payload:    map[string]any{"graph_id": "repo-app", "name": "my-service"},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-runtime",
			ScopeID:  "scope-app",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-app",
				"language":      "dockerfile",
				"relative_path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
				},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-workflow",
			ScopeID:  "scope-app",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-app",
				"language":      "yaml",
				"relative_path": ".github/workflows/build.yaml",
				"parsed_file_data": map[string]any{
					"artifact_type": "github_actions_workflow",
				},
			},
			ObservedAt: now,
		},
	}
	infraEnvelopes := []facts.Envelope{
		{
			FactID:   "fact-infra-env",
			ScopeID:  "scope-infra",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-infra",
				"relative_path": "environments/prod/terraform.tfvars",
			},
			ObservedAt: now,
		},
	}

	relationshipLoader := &stubResolvedRelationshipLoader{
		repoResolved: []relationships.ResolvedRelationship{
			{
				SourceRepoID:     "repo-infra",
				TargetRepoID:     "repo-app",
				RelationshipType: relationships.RelProvisionsDependencyFor,
				Confidence:       0.94,
				Details: map[string]any{
					"evidence_kinds": []any{platformEvidenceKind},
				},
			},
		},
	}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &scopedFactLoader{
			envelopesByScope: map[string][]facts.Envelope{
				"scope-app":   sourceEnvelopes,
				"scope-infra": infraEnvelopes,
			},
		},
		ResolvedLoader: relationshipLoader,
		ScopeResolver: &stubScopeResolver{
			generations: map[string]workload.RepoScopeIdentity{
				"repo-infra": {ScopeID: "scope-infra", GenerationID: "gen-infra-1"},
			},
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-incoming-provisioning",
		ScopeID:         "scope-app",
		GenerationID:    "gen-app-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-app"},
		RelatedScopeIDs: []string{"scope-app"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, deploymentEnvs, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if got, want := relationshipLoader.repoIDs, []string{"repo-app"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("repo-scoped relationship lookup repoIDs = %v, want %v", got, want)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := candidates[0].ProvisioningRepoIDs, []string{"repo-infra"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("ProvisioningRepoIDs = %v, want %v", got, want)
	}
	if got := candidates[0].ProvisioningEvidenceKinds["repo-infra"]; len(got) != 1 || got[0] != platformEvidenceKind {
		t.Fatalf("ProvisioningEvidenceKinds[repo-infra] = %v, want [%s]", got, platformEvidenceKind)
	}
	if got, want := deploymentEnvs["repo-infra"], []string{"prod"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("deploymentEnvs[repo-infra] = %v, want %v", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderSkipsCrossRepoWhenResolverNil(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()

	// Source repo with K8s signal but no overlays. Deployment repo linked via
	// resolved relationship, but ScopeResolver is nil → no cross-repo env loading.
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &stubFactLoader{
			envelopes: []facts.Envelope{
				{
					FactID: "fact-repo", ScopeID: "scope-app", FactKind: "repository",
					Payload:    map[string]any{"graph_id": "repo-app", "name": "my-service"},
					ObservedAt: now,
				},
				{
					FactID: "fact-file-k8s", ScopeID: "scope-app", FactKind: "file",
					Payload: map[string]any{
						"repo_id": "repo-app", "language": "yaml",
						"relative_path": "k8s/deployment.yaml",
						"parsed_file_data": map[string]any{
							"k8s_resources": []any{
								map[string]any{"kind": "Deployment", "namespace": ""},
							},
						},
					},
					ObservedAt: now,
				},
			},
		},
		ResolvedLoader: &stubResolvedRelationshipLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-deploy",
					TargetRepoID:     "repo-app",
					RelationshipType: relationships.RelDeploysFrom,
					Confidence:       0.96,
					Details: map[string]any{
						"evidence_kinds": []any{string(relationships.EvidenceKindKustomizeResource)},
					},
				},
			},
		},
		// ScopeResolver intentionally nil.
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-no-resolver",
		ScopeID:         "scope-app",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-app"},
		RelatedScopeIDs: []string{"scope-app"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, deploymentEnvs, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	// Without ScopeResolver, deployment repo envs should be empty.
	if envs := deploymentEnvs["repo-deploy"]; len(envs) != 0 {
		t.Fatalf("deploymentEnvs[repo-deploy] = %v, want empty (no ScopeResolver)", envs)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderSkipsSameRepoDeployment(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()

	// Source repo that also has its own overlays. DeploymentRepoID == RepoID.
	// Environments should come from source facts, not trigger a cross-repo load.
	sourceEnvelopes := []facts.Envelope{
		{
			FactID: "fact-repo", ScopeID: "scope-app", FactKind: "repository",
			Payload:    map[string]any{"graph_id": "repo-self-deploy", "name": "self-deploy-svc"},
			ObservedAt: now,
		},
		{
			FactID: "fact-file-k8s", ScopeID: "scope-app", FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-self-deploy", "language": "yaml",
				"relative_path": "k8s/deployment.yaml",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{"kind": "Deployment", "namespace": ""},
					},
				},
			},
			ObservedAt: now,
		},
		{
			FactID: "fact-file-overlay", ScopeID: "scope-app", FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-self-deploy", "language": "yaml",
				"relative_path":    "overlays/staging/kustomization.yaml",
				"parsed_file_data": map[string]any{},
			},
			ObservedAt: now,
		},
	}

	resolver := &stubScopeResolver{calls: 0}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:    &stubFactLoader{envelopes: sourceEnvelopes},
		ScopeResolver: resolver,
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-self-deploy",
		ScopeID:         "scope-app",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-self-deploy"},
		RelatedScopeIDs: []string{"scope-app"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	candidates, deploymentEnvs, err := loader.LoadWorkloadProjectionInputs(context.Background(), intent)
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	// Source repo's own overlays should be present.
	if envs := deploymentEnvs["repo-self-deploy"]; len(envs) != 1 || envs[0] != "stage" {
		t.Fatalf("deploymentEnvs[repo-self-deploy] = %v, want [stage]", envs)
	}

	// ScopeResolver should NOT be called for same-repo deployment.
	if resolver.calls != 0 {
		t.Fatalf("ScopeResolver.calls = %d, want 0 (no cross-repo lookup for same repo)", resolver.calls)
	}
}

// -- test fakes for cross-repo loading --

type scopedFactLoader struct {
	envelopesByScope map[string][]facts.Envelope
	calls            int
	kindCalls        []scopedFactKindCall
}

type scopedFactKindCall struct {
	scopeID string
	kinds   []string
}

func (f *scopedFactLoader) ListFacts(_ context.Context, scopeID, _ string) ([]facts.Envelope, error) {
	f.calls++
	envelopes, ok := f.envelopesByScope[scopeID]
	if !ok {
		return nil, fmt.Errorf("no envelopes for scope %q", scopeID)
	}
	return envelopes, nil
}

func (f *scopedFactLoader) ListFactsByKind(
	_ context.Context,
	scopeID string,
	_ string,
	factKinds []string,
) ([]facts.Envelope, error) {
	f.kindCalls = append(f.kindCalls, scopedFactKindCall{
		scopeID: scopeID,
		kinds:   append([]string(nil), factKinds...),
	})
	envelopes, ok := f.envelopesByScope[scopeID]
	if !ok {
		return nil, fmt.Errorf("no envelopes for scope %q", scopeID)
	}
	allowed := make(map[string]struct{}, len(factKinds))
	for _, factKind := range factKinds {
		allowed[factKind] = struct{}{}
	}
	filtered := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		if _, ok := allowed[envelope.FactKind]; ok {
			filtered = append(filtered, envelope)
		}
	}
	return filtered, nil
}

type stubScopeResolver struct {
	generations map[string]workload.RepoScopeIdentity
	calls       int
}

func (r *stubScopeResolver) ResolveRepoActiveGenerations(
	_ context.Context,
	repoIDs []string,
) (map[string]workload.RepoScopeIdentity, error) {
	r.calls++
	result := make(map[string]workload.RepoScopeIdentity)
	for _, id := range repoIDs {
		if identity, ok := r.generations[id]; ok {
			result[id] = identity
		}
	}
	return result, nil
}

func TestWorkloadProjectionInputsDeferWhileCorpusResolutionIncomplete(t *testing.T) {
	t.Parallel()

	resolvedLoader := &stubResolvedRelationshipLoader{}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:     &stubFactLoader{envelopes: dockerfileLoaderEnvelopes()},
		ResolvedLoader: resolvedLoader,
		// Own generation is active, but a foreign scope's resolution has not
		// activated yet: the by-repos read would serve a partial set (#6184).
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"gen-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, nil
		},
	}

	_, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), dockerfileLoaderIntent())
	if err == nil {
		t.Fatal("LoadWorkloadProjectionInputs() error = nil, want resolution-not-ready deferral while a foreign generation is inactive")
	}
	var deferral workloadMaterializationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("LoadWorkloadProjectionInputs() error type = %T, want workloadMaterializationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs after activation")
	}
	if got, want := deferral.FailureClass(), WorkloadMaterializationResolutionNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if resolvedLoader.calls != 0 || resolvedLoader.repoCalls != 0 {
		t.Fatalf("resolved loader calls = %d/%d, want 0/0: the gate must fire before the fail-open read",
			resolvedLoader.calls, resolvedLoader.repoCalls)
	}
}

func TestWorkloadProjectionInputsProceedWhenCorpusResolutionComplete(t *testing.T) {
	t.Parallel()

	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:             &stubFactLoader{envelopes: dockerfileLoaderEnvelopes()},
		ResolvedLoader:         &stubResolvedRelationshipLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"gen-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return true, nil
		},
	}

	_, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), dockerfileLoaderIntent())
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v, want nil when own and corpus resolution are complete", err)
	}
}

// TestWorkloadProjectionInputsDeferWhenCorpusFenceFlipsAfterRead pins the
// #6730 Codex P1: the corpus fence is a check-then-read across two separate
// Postgres queries, so a scope that advances its active generation after the
// pre-read fence but before the by-repos resolved read leaves the pass
// holding a mixed-corpus input it would then succeed on (never reopened).
// The pass must re-evaluate the fence after the foreign read and defer when
// it flipped.
func TestWorkloadProjectionInputsDeferWhenCorpusFenceFlipsAfterRead(t *testing.T) {
	t.Parallel()

	calls := 0
	resolvedLoader := &stubResolvedRelationshipLoader{}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:             &stubFactLoader{envelopes: dockerfileLoaderEnvelopes()},
		ResolvedLoader:         resolvedLoader,
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"gen-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			calls++
			// Pass the pre-read fence, fail the post-read recheck: a
			// foreign scope advanced mid-pass.
			return calls == 1, nil
		},
	}

	_, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), dockerfileLoaderIntent())
	if err == nil {
		t.Fatal("LoadWorkloadProjectionInputs() error = nil, want resolution-not-ready deferral when the corpus fence flips after the foreign read")
	}
	var deferral workloadMaterializationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("LoadWorkloadProjectionInputs() error type = %T, want workloadMaterializationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs on the settled corpus")
	}
	if resolvedLoader.calls == 0 && resolvedLoader.repoCalls == 0 {
		t.Fatal("resolved loader was never consulted: the flip must happen after the foreign read, not before the pre-read fence")
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderWrapsFactLoadError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("fact store unavailable")
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: &errorFactLoader{err: sentinel},
	}
	_, err := loader.LoadWorkloadProjectionScopeInputs(context.Background(), reducercontract.Intent{
		ScopeID:      "scope-err",
		GenerationID: "gen-err",
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadWorkloadProjectionScopeInputs() error = %v, want wrapped %v", err, sentinel)
	}
}

func TestAdmittedCorrelatedWorkloadCandidatesWrapsEvaluationError(t *testing.T) {
	t.Parallel()

	_, err := admittedCorrelatedWorkloadCandidates(
		reducercontract.Intent{
			IntentID:     "intent-err",
			ScopeID:      "scope-err",
			GenerationID: "gen-err",
			SourceSystem: "",
		},
		[]workload.WorkloadCandidate{
			{
				RepoID:       "repo-err",
				RepoName:     "svc",
				WorkloadName: "svc",
				Confidence:   0.95,
				Provenance:   []string{"dockerfile_runtime"},
			},
		},
	)
	if err == nil {
		t.Fatal("admittedCorrelatedWorkloadCandidates() error = nil, want wrapped evaluation error")
	}
	inner := errors.Unwrap(err)
	if inner == nil {
		t.Fatalf("admittedCorrelatedWorkloadCandidates() error %q dropped wrapped cause", err)
	}
	if errors.Unwrap(inner) == nil {
		t.Fatalf("admittedCorrelatedWorkloadCandidates() inner error %q dropped engine cause", inner)
	}
}
