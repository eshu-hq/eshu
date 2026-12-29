// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestExtractWorkloadCandidatesFromK8sResourceFacts(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-payments",
				"name":     "payments",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-payments",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{
							"name":      "payments",
							"kind":      "Deployment",
							"namespace": "production",
						},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	c := candidates[0]
	if c.RepoID != "repo-payments" {
		t.Errorf("RepoID = %q, want repo-payments", c.RepoID)
	}
	if c.RepoName != "payments" {
		t.Errorf("RepoName = %q, want payments", c.RepoName)
	}
	if len(c.ResourceKinds) != 1 || c.ResourceKinds[0] != "deployment" {
		t.Errorf("ResourceKinds = %v, want [deployment]", c.ResourceKinds)
	}
	if len(c.Namespaces) != 1 || c.Namespaces[0] != "production" {
		t.Errorf("Namespaces = %v, want [production]", c.Namespaces)
	}
}

func TestExtractWorkloadCandidatesIncludesNestedOpenAPIEndpoints(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-service-api",
				"name":     "service-api",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-runtime",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-service-api",
				"relative_path":    "Dockerfile",
				"language":         "dockerfile",
				"parsed_file_data": map[string]any{"dockerfile_stages": []any{map[string]any{"name": "runner"}}},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-spec",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-service-api",
				"relative_path": "specs/index.yaml",
				"parsed_file_data": map[string]any{
					"source": `
openapi: 3.1.0
info:
  version: v3
paths:
  $ref: './paths/index.yaml'
`,
				},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-paths",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-service-api",
				"relative_path": "specs/paths/index.yaml",
				"parsed_file_data": map[string]any{
					"source": `
/widgets:
  $ref: './widgets.yaml'
`,
				},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-route",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-service-api",
				"relative_path": "specs/paths/widgets.yaml",
				"parsed_file_data": map[string]any{
					"source": `
get:
  operationId: listWidgets
post:
  operationId: createWidget
`,
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := len(candidates[0].APIEndpoints), 1; got != want {
		t.Fatalf("len(APIEndpoints) = %d, want %d", got, want)
	}
	endpoint := candidates[0].APIEndpoints[0]
	if got, want := endpoint.Path, "/widgets"; got != want {
		t.Fatalf("endpoint.Path = %q, want %q", got, want)
	}
	if got, want := endpoint.Methods, []string{"get", "post"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("endpoint.Methods = %#v, want %#v", got, want)
	}
	if got, want := endpoint.OperationIDs, []string{"createWidget", "listWidgets"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("endpoint.OperationIDs = %#v, want %#v", got, want)
	}
}

func TestExtractWorkloadCandidatesIncludesFrameworkRouteEndpoints(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-service-api",
				"name":     "service-api",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-app",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-service-api",
				"relative_path": "src/app.py",
				"parsed_file_data": map[string]any{
					"framework_semantics": map[string]any{
						"frameworks": []any{"fastapi"},
						"fastapi": map[string]any{
							"route_paths":   []any{"/health"},
							"route_methods": []any{"GET"},
						},
					},
					"k8s_resources": []any{
						map[string]any{"name": "service-api", "kind": "Deployment"},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := len(candidates[0].APIEndpoints), 1; got != want {
		t.Fatalf("len(APIEndpoints) = %d, want %d", got, want)
	}
	endpoint := candidates[0].APIEndpoints[0]
	if got, want := endpoint.SourceKinds, []string{"framework:fastapi"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("endpoint.SourceKinds = %#v, want %#v", got, want)
	}
	if got, want := endpoint.Path, "/health"; got != want {
		t.Fatalf("endpoint.Path = %q, want %q", got, want)
	}
}

func TestExtractWorkloadCandidatesIncludesNextJSRouteEndpoints(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-web-api",
				"name":     "web-api",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-route",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-web-api",
				"relative_path": "src/app/api/catalog/route.ts",
				"parsed_file_data": map[string]any{
					"framework_semantics": map[string]any{
						"frameworks": []any{"nextjs"},
						"nextjs": map[string]any{
							"module_kind":    "route",
							"route_segments": []any{"api", "catalog"},
							"route_verbs":    []any{"GET", "POST"},
						},
					},
					"k8s_resources": []any{
						map[string]any{"name": "web-api", "kind": "Deployment"},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := len(candidates[0].APIEndpoints), 1; got != want {
		t.Fatalf("len(APIEndpoints) = %d, want %d", got, want)
	}
	endpoint := candidates[0].APIEndpoints[0]
	if got, want := endpoint.SourceKinds, []string{"framework:nextjs"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("endpoint.SourceKinds = %#v, want %#v", got, want)
	}
	if got, want := endpoint.Path, "/api/catalog"; got != want {
		t.Fatalf("endpoint.Path = %q, want %q", got, want)
	}
	if got, want := endpoint.Methods, []string{"get", "post"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("endpoint.Methods = %#v, want %#v", got, want)
	}
}

func TestExtractWorkloadCandidatesFromArgoCDApplicationFacts(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-api",
				"name":     "api-service",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-api",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":        "api-service",
							"source_repo": "https://github.com/org/deploy-manifests",
							"source_path": "apps/api-service",
						},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	c := candidates[0]
	if c.RepoID != "repo-api" {
		t.Errorf("RepoID = %q, want repo-api", c.RepoID)
	}
	if c.RepoName != "api-service" {
		t.Errorf("RepoName = %q, want api-service", c.RepoName)
	}
	if got, want := c.Classification, "utility"; got != want {
		t.Errorf("Classification = %q, want %q", got, want)
	}
	if got, want := c.Confidence, 0.95; got < want {
		t.Errorf("Confidence = %f, want >= %f", got, want)
	}
	if len(c.Provenance) == 0 || c.Provenance[0] != "argocd_application" {
		t.Errorf("Provenance = %v, want first entry argocd_application", c.Provenance)
	}
}

func TestExtractWorkloadCandidatesKeepsConfigOnlyArgoCDRepoAsUtility(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-deploy",
				"name":     "deploy-repo",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-argocd",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-deploy",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":        "service-gha",
							"source_repo": "https://github.com/org/service-gha",
							"source_path": "deploy/kubernetes",
						},
					},
				},
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-configmap",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-deploy",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{
							"name":      "shared-config",
							"kind":      "ConfigMap",
							"namespace": "argocd",
						},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if got, want := candidates[0].Classification, "utility"; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
}

func TestExtractWorkloadCandidatesSkipsRepoWithoutWorkloadSignals(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-docs",
				"name":     "documentation",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-docs",
				"parsed_file_data": map[string]any{
					"k8s_resources":       []any{},
					"argocd_applications": []any{},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 0 {
		t.Fatalf("len(candidates) = %d, want 0 (no workload signals)", len(candidates))
	}
}

func TestExtractWorkloadCandidatesDeduplicatesKindsAndNamespaces(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-svc",
				"name":     "svc",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-svc",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{"name": "svc", "kind": "Deployment", "namespace": "prod"},
						map[string]any{"name": "svc-worker", "kind": "Deployment", "namespace": "prod"},
						map[string]any{"name": "svc-cron", "kind": "CronJob", "namespace": "staging"},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	c := candidates[0]
	if len(c.ResourceKinds) != 2 {
		t.Fatalf("ResourceKinds = %v, want 2 unique kinds", c.ResourceKinds)
	}
	if len(c.Namespaces) != 2 {
		t.Fatalf("Namespaces = %v, want 2 unique namespaces", c.Namespaces)
	}
}

func TestExtractWorkloadCandidatesEmptyEnvelopes(t *testing.T) {
	t.Parallel()

	candidates, envs := ExtractWorkloadCandidates(nil)
	if len(candidates) != 0 {
		t.Fatalf("len(candidates) = %d, want 0", len(candidates))
	}
	if len(envs) != 0 {
		t.Fatalf("len(envs) = %d, want 0", len(envs))
	}
}

func TestExtractWorkloadCandidatesOverlayEnvironments(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-app",
				"name":     "app",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-app",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{"name": "app", "kind": "Deployment", "namespace": "default"},
					},
				},
				"relative_path": "overlays/production/deployment.yaml",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-2",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id": "repo-app",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{"name": "app", "kind": "Deployment", "namespace": "default"},
					},
				},
				"relative_path": "overlays/staging/deployment.yaml",
			},
			ObservedAt: now,
		},
	}

	_, deploymentEnvs := ExtractWorkloadCandidates(envelopes)
	envs := deploymentEnvs["repo-app"]
	if len(envs) != 2 {
		t.Fatalf("deployment environments for repo-app = %v, want 2 entries", envs)
	}
}

func TestExtractWorkloadCandidatesIncludesDockerfileRuntimeSignals(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-edge-api",
				"name":     "edge-api",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-edge-api",
				"language":      "dockerfile",
				"relative_path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{
						map[string]any{"name": "runtime"},
					},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if got, want := candidate.Classification, "service"; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
	if got, want := candidate.Confidence, 0.75; got < want {
		t.Fatalf("Confidence = %f, want >= %f", got, want)
	}
	if len(candidate.Provenance) == 0 || candidate.Provenance[0] != "dockerfile_runtime" {
		t.Fatalf("Provenance = %v, want first entry dockerfile_runtime", candidate.Provenance)
	}
}

func TestExtractWorkloadCandidatesClassifiesJenkinsOnlyRepoAsUtility(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-automation",
				"name":     "automation-shared",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-automation",
				"language":      "groovy",
				"relative_path": "Jenkinsfile",
				"parsed_file_data": map[string]any{
					"jenkins_pipeline_calls": []any{"deployShared"},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if got, want := candidate.Classification, "utility"; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
	if got, want := candidate.Confidence, 0.60; got >= want {
		t.Fatalf("Confidence = %f, want < %f for utility-only candidate", got, want)
	}
	if len(candidate.Provenance) == 0 || candidate.Provenance[0] != "jenkins_pipeline" {
		t.Fatalf("Provenance = %v, want first entry jenkins_pipeline", candidate.Provenance)
	}
}

func TestExtractWorkloadCandidatesIncludesGitHubActionsArtifactType(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-ci",
				"name":     "ci-service",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-ci",
				"language":      "yaml",
				"relative_path": ".github/workflows/main.yml",
				"parsed_file_data": map[string]any{
					"artifact_type": "github_actions_workflow",
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if got, want := candidate.Classification, "utility"; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
	if !HasProvenance(candidate.Provenance, "github_actions_workflow") {
		t.Fatalf("Provenance = %v, want github_actions_workflow", candidate.Provenance)
	}
}

func TestExtractWorkloadCandidatesRecognizesGroovyPipelineCallsOutsideJenkinsfile(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-release-automation",
				"name":     "release-automation",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-release-automation",
				"language":      "groovy",
				"relative_path": "vars/releasePipeline.groovy",
				"parsed_file_data": map[string]any{
					"pipeline_calls": []any{"pipeline"},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if got, want := candidate.Classification, "utility"; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
	if len(candidate.Provenance) == 0 || candidate.Provenance[0] != "jenkins_pipeline" {
		t.Fatalf("Provenance = %v, want first entry jenkins_pipeline", candidate.Provenance)
	}
}

// TestExtractWorkloadCandidatesIncludesDockerComposeArtifactType is a
// regression test for #4771: the parser (templated_detection.go) sets
// artifact_type=="docker_compose" for compose files, but candidate_loader.go
// only ever checked the never-produced docker_compose_services key, so
// SignalDockerComposeRuntime could never fire from real parser output. A
// compose.yaml file with no docker_compose_services key (matching real
// parser output) must still produce the docker_compose_runtime signal.
func TestExtractWorkloadCandidatesIncludesDockerComposeArtifactType(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-compose",
				"name":     "compose-service",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-compose",
				"language":      "yaml",
				"relative_path": "compose.yaml",
				"parsed_file_data": map[string]any{
					"artifact_type": "docker_compose",
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if !HasProvenance(candidate.Provenance, "docker_compose_runtime") {
		t.Fatalf("Provenance = %v, want docker_compose_runtime", candidate.Provenance)
	}
}

// TestExtractWorkloadCandidatesGitHubActionsFiresWithoutDeadTriggerKeys locks
// in that removing the dead github_actions_workflow_triggers and
// github_actions_reusable_workflow_refs key-reads (#4771; no parser ever
// produces them) does not regress GitHub Actions detection, which already
// fires from the real artifact_type=="github_actions_workflow" parser output.
func TestExtractWorkloadCandidatesGitHubActionsFiresWithoutDeadTriggerKeys(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-ci-only",
				"name":     "ci-only-service",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-ci-only",
				"language":      "yaml",
				"relative_path": ".github/workflows/deploy.yml",
				"parsed_file_data": map[string]any{
					"artifact_type": "github_actions_workflow",
				},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if !HasProvenance(candidate.Provenance, "github_actions_workflow") {
		t.Fatalf("Provenance = %v, want github_actions_workflow", candidate.Provenance)
	}
}

// TestExtractWorkloadCandidatesJenkinsfileFiresWithoutDeadPipelineCallsKey
// locks in that removing the dead jenkins_pipeline_calls key-read (#4771; no
// parser ever produces it) does not regress Jenkinsfile detection, which
// already fires by path alone via isJenkinsArtifact's Jenkinsfile-name check.
func TestExtractWorkloadCandidatesJenkinsfileFiresWithoutDeadPipelineCallsKey(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-jenkins-only",
				"name":     "jenkins-only-service",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-jenkins-only",
				"language":         "groovy",
				"relative_path":    "Jenkinsfile",
				"parsed_file_data": map[string]any{},
			},
			ObservedAt: now,
		},
	}

	candidates, _ := ExtractWorkloadCandidates(envelopes)
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}

	candidate := candidates[0]
	if !HasProvenance(candidate.Provenance, "jenkins_pipeline") {
		t.Fatalf("Provenance = %v, want jenkins_pipeline", candidate.Provenance)
	}
}

// noiseRepoEnvelopes builds a repository fact plus one file fact per entry
// for the #12571 workload-noise regression tests.
func noiseRepoEnvelopes(repoID, repoName string, files []map[string]any) []facts.Envelope {
	now := time.Now().UTC()
	envelopes := []facts.Envelope{{
		FactID:     "fact-repo-" + repoID,
		FactKind:   "repository",
		Payload:    map[string]any{"graph_id": repoID, "name": repoName},
		ObservedAt: now,
	}}
	for i, file := range files {
		payload := map[string]any{"repo_id": repoID}
		for key, value := range file {
			payload[key] = value
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:     repoID + "-file-" + string(rune('a'+i)),
			FactKind:   "file",
			Payload:    payload,
			ObservedAt: now,
		})
	}
	return envelopes
}

func noiseDockerfile(path string) map[string]any {
	return map[string]any{
		"language":      "dockerfile",
		"relative_path": path,
		"parsed_file_data": map[string]any{
			"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
		},
	}
}

func noiseChart(path, chartType string) map[string]any {
	return map[string]any{
		"language":         "yaml",
		"relative_path":    path,
		"parsed_file_data": map[string]any{"chart_type": chartType},
	}
}

func noiseValues(path string) map[string]any {
	return map[string]any{
		"language":         "yaml",
		"relative_path":    path,
		"parsed_file_data": map[string]any{},
	}
}

func TestExtractWorkloadCandidatesSkipsFixtureAndExampleDockerfiles(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"testdata/Dockerfile",
		"pkg/x/fixtures/Dockerfile",
		"pkg/foo/testdata/app/Dockerfile",
		"examples/demo/Dockerfile",
		"test/fixtures/Dockerfile",
		"web/__tests__/Dockerfile",
		"Examples/Demo/Dockerfile",
	} {
		path := path
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			candidates, _ := ExtractWorkloadCandidates(noiseRepoEnvelopes(
				"repo-lib", "lib", []map[string]any{noiseDockerfile(path)},
			))
			if len(candidates) != 0 {
				t.Fatalf("candidates = %+v, want none for fixture Dockerfile %q", candidates, path)
			}
		})
	}
}

func TestExtractWorkloadCandidatesKeepsDockerfileInExampleNamedServiceDir(t *testing.T) {
	t.Parallel()

	candidates, _ := ExtractWorkloadCandidates(noiseRepoEnvelopes(
		"repo-svc", "svc", []map[string]any{noiseDockerfile("services/example-api/Dockerfile")},
	))
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if !HasProvenance(candidates[0].Provenance, "dockerfile_runtime") {
		t.Fatalf("Provenance = %v, want dockerfile_runtime", candidates[0].Provenance)
	}
	if got := candidates[0].Classification; got != "service" {
		t.Fatalf("Classification = %q, want service", got)
	}
}

func TestExtractWorkloadCandidatesSkipsHelmLibraryChart(t *testing.T) {
	t.Parallel()

	for _, chartType := range []string{"library", "Library"} {
		candidates, _ := ExtractWorkloadCandidates(noiseRepoEnvelopes(
			"repo-helm-lib", "helm-lib", []map[string]any{noiseChart("Chart.yaml", chartType)},
		))
		if len(candidates) != 0 {
			t.Fatalf("chart_type %q: candidates = %+v, want none for library chart", chartType, candidates)
		}
	}
}

func TestExtractWorkloadCandidatesClassifiesMultiChartRepoAsUtility(t *testing.T) {
	t.Parallel()

	candidates, envs := ExtractWorkloadCandidates(noiseRepoEnvelopes(
		"repo-charts", "helm-charts", []map[string]any{
			noiseChart("charts/alpha/Chart.yaml", "application"),
			noiseChart("charts/beta/Chart.yaml", "application"),
			noiseValues("charts/alpha/values-prod.yaml"),
			noiseValues("charts/beta/values-qa.yaml"),
		},
	))
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	candidate := candidates[0]
	if got := candidate.Classification; got != "utility" {
		t.Fatalf("Classification = %q, want utility for multi-chart repository", got)
	}
	if !HasProvenance(candidate.Provenance, "helm_chart_repository") {
		t.Fatalf("Provenance = %v, want helm_chart_repository marker", candidate.Provenance)
	}
	result := BuildProjectionRows(candidates, envs)
	if got := len(result.WorkloadRows); got != 0 {
		t.Fatalf("len(WorkloadRows) = %d, want 0 for multi-chart repository", got)
	}
}

func TestExtractWorkloadCandidatesCountsDuplicateChartFactsOnce(t *testing.T) {
	t.Parallel()

	candidates, _ := ExtractWorkloadCandidates(noiseRepoEnvelopes(
		"repo-app", "app", []map[string]any{
			noiseChart("chart/Chart.yaml", "application"),
			noiseChart("chart/Chart.yaml", "application"),
		},
	))
	if len(candidates) != 1 || candidates[0].Classification != "service" {
		t.Fatalf("candidates = %+v, want one service for a re-emitted single chart", candidates)
	}
}

func TestExtractWorkloadCandidatesKeepsSingleChartRepoAsService(t *testing.T) {
	t.Parallel()

	candidates, envs := ExtractWorkloadCandidates(noiseRepoEnvelopes(
		"repo-app", "app", []map[string]any{
			noiseChart("chart/Chart.yaml", "application"),
			noiseChart("chart/charts/common/Chart.yaml", "library"),
			noiseValues("chart/values-prod.yaml"),
		},
	))
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	candidate := candidates[0]
	if got := candidate.Classification; got != "service" {
		t.Fatalf("Classification = %q, want service for single-chart repo", got)
	}
	if HasProvenance(candidate.Provenance, "helm_chart_repository") {
		t.Fatalf("Provenance = %v, want no helm_chart_repository marker", candidate.Provenance)
	}
	result := BuildProjectionRows(candidates, envs)
	if got := len(result.WorkloadRows); got != 1 {
		t.Fatalf("len(WorkloadRows) = %d, want 1 for single-chart service", got)
	}
}

func TestExtractWorkloadCandidatesKeepsMultiChartRepoWithRuntimeAsService(t *testing.T) {
	t.Parallel()

	charts := []map[string]any{
		noiseChart("charts/alpha/Chart.yaml", "application"),
		noiseChart("charts/beta/Chart.yaml", "application"),
	}
	deployment := map[string]any{
		"relative_path": "k8s/deployment.yaml",
		"parsed_file_data": map[string]any{
			"k8s_resources": []any{map[string]any{"name": "app", "kind": "Deployment", "namespace": "prod"}},
		},
	}
	for name, extra := range map[string]map[string]any{
		"dockerfile": noiseDockerfile("Dockerfile"),
		"deployment": deployment,
	} {
		files := append(append([]map[string]any(nil), charts...), extra)
		candidates, _ := ExtractWorkloadCandidates(noiseRepoEnvelopes("repo-mixed", "mixed", files))
		if len(candidates) != 1 {
			t.Fatalf("%s: len(candidates) = %d, want 1", name, len(candidates))
		}
		if got := candidates[0].Classification; got != "service" {
			t.Fatalf("%s: Classification = %q, want service", name, got)
		}
	}
}

func TestExtractWorkloadCandidatesKeepsUmbrellaChartWithVendoredSubchartsAsService(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files []map[string]any
	}{
		{
			name: "nested umbrella with vendored application subchart",
			files: []map[string]any{
				noiseChart("chart/Chart.yaml", "application"),
				noiseChart("chart/charts/redis/Chart.yaml", "application"),
				noiseValues("chart/values-prod.yaml"),
			},
		},
		{
			name: "root umbrella with vendored application subchart",
			files: []map[string]any{
				noiseChart("Chart.yaml", "application"),
				noiseChart("charts/redis/Chart.yaml", "application"),
				noiseValues("values-prod.yaml"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			candidates, envs := ExtractWorkloadCandidates(noiseRepoEnvelopes("repo-umbrella", "umbrella-app", tc.files))
			if len(candidates) != 1 {
				t.Fatalf("len(candidates) = %d, want 1", len(candidates))
			}
			if got := candidates[0].Classification; got != "service" {
				t.Fatalf("Classification = %q, want service", got)
			}
			if HasProvenance(candidates[0].Provenance, "helm_chart_repository") {
				t.Fatalf("Provenance = %v, want no helm_chart_repository marker", candidates[0].Provenance)
			}
			result := BuildProjectionRows(candidates, envs)
			if got := len(result.WorkloadRows); got != 1 {
				t.Fatalf("len(WorkloadRows) = %d, want 1", got)
			}
		})
	}
}
