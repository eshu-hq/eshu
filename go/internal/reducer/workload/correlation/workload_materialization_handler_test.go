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

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestWorkloadMaterializationHandlerMaterializesFromFacts(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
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
				FactID:   "fact-file",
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
		},
	}

	executor := &recordingCypherExecutor{}
	materializer := workload.NewWorkloadMaterializer(executor)

	handler := WorkloadMaterializationHandler{
		FactLoader:   loader,
		Materializer: materializer,
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-1",
		ScopeID:         "scope-payments",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-payments"},
		RelatedScopeIDs: []string{"scope-payments"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", result.Status)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	// One full read by the default input loader; Handle reuses the already-loaded
	// repository facts for the #7285 full-generation retract gate (#13039).
	if loader.calls != 1 {
		t.Fatalf("FactLoader.ListFacts calls = %d, want 1", loader.calls)
	}
	if len(executor.calls) == 0 {
		t.Fatal("CypherExecutor calls = 0, want > 0")
	}
}

// productiveWorkloadGateLoader feeds one repository plus one Deployment so the
// handler commits workload rows for the emit-gate tests.
func productiveWorkloadGateLoader(now time.Time) *stubFactLoader {
	return &stubFactLoader{
		envelopes: []facts.Envelope{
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
				FactID:   "fact-file",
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
		},
	}
}

func productiveWorkloadGateIntent(now time.Time) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:        "intent-wm-gate",
		ScopeID:         "scope-payments",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-payments"},
		RelatedScopeIDs: []string{"scope-payments"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}
}

// TestWorkloadMaterializationReportsAffectedRepos pins the #6785 emit gate: a
// productive run reports the affected-repo count for the refresh ACK.
func TestWorkloadMaterializationReportsAffectedRepos(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:    productiveWorkloadGateLoader(now),
		Materializer:  workload.NewWorkloadMaterializer(executor),
		AffectedGraph: &stubAffectedGraph{rows: []map[string]any{{"repo_id": "repo-payments"}}},
	}
	result, err := handler.Handle(context.Background(), productiveWorkloadGateIntent(now))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want the committed rows")
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Errorf("refresh_affected_repos = %v, want 1", got)
	}
}

// TestWorkloadMaterializationGateErrorFailsOpen pins fail-open: a gate read
// error must not suppress the refresh.
func TestWorkloadMaterializationGateErrorFailsOpen(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:    productiveWorkloadGateLoader(now),
		Materializer:  workload.NewWorkloadMaterializer(executor),
		AffectedGraph: &stubAffectedGraph{err: errors.New("graph down")},
	}
	result, err := handler.Handle(context.Background(), productiveWorkloadGateIntent(now))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Errorf("refresh_affected_repos = %v, want 1 (fail open)", got)
	}
}

func TestWorkloadMaterializationHandlerNoCandidatesSucceeds(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactID:   "fact-repo",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-docs",
					"name":     "docs",
				},
				ObservedAt: now,
			},
		},
	}

	handler := WorkloadMaterializationHandler{
		FactLoader:     loader,
		Materializer:   workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
		PhasePublisher: &recordingGraphProjectionPhasePublisher{},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-2",
		ScopeID:         "scope-docs",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-docs"},
		RelatedScopeIDs: []string{"scope-docs"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", result.Status)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 (no candidates)", result.CanonicalWrites)
	}
}

func TestWorkloadMaterializationHandlerPublishesPhaseWhenNoCandidates(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactID:   "fact-repo",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-docs",
					"name":     "docs",
				},
				ObservedAt: now,
			},
		},
	}
	publisher := &recordingGraphProjectionPhasePublisher{}

	handler := WorkloadMaterializationHandler{
		FactLoader:     loader,
		Materializer:   workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
		PhasePublisher: publisher,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:        "intent-wm-phase-none",
		ScopeID:         "scope-docs",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-docs"},
		RelatedScopeIDs: []string{"scope-docs"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	// Two publishes on the zero-candidate path (#2891): the existing per-EntityKey
	// workload phase row (calls[0]) AND the additive deterministic per-repo
	// readiness row for every repo in scope (calls[1]), so a route-only repo's
	// handles_route gate still resolves.
	if got, want := len(publisher.calls), 2; got != want {
		t.Fatalf("publisher call count = %d, want %d", got, want)
	}
	if got, want := publisher.calls[0][0].Key.Keyspace, readiness.KeyspaceServiceUID; got != want {
		t.Fatalf("published keyspace = %q, want %q", got, want)
	}
	if got, want := publisher.calls[0][0].Phase, readiness.PhaseWorkloadMaterialization; got != want {
		t.Fatalf("published phase = %q, want %q", got, want)
	}
	// The additive batch carries the deterministic per-repo readiness key the
	// handles_route/runs_in consumer reconstructs.
	repoKey := readiness.WorkloadMaterializationRepoReadinessKey("scope-docs", "repo-docs", "gen-1")
	if !publishedReadinessKey(publisher, repoKey) {
		t.Fatalf("repo-keyed readiness row %+v not published; calls=%+v", repoKey, publisher.calls)
	}
}

func TestWorkloadMaterializationHandlerUsesCorrelatedInputsByDefault(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactID:   "fact-repo",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-service",
					"name":     "service-repo",
				},
				ObservedAt: now,
			},
			{
				FactID:   "fact-file",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-service",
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
		},
	}

	handler := WorkloadMaterializationHandler{
		FactLoader:   loader,
		Materializer: workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-correlation-default",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", result.Status)
	}
	if got, want := result.CanonicalWrites, 0; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d for low-confidence dockerfile-only evidence", got, want)
	}
}

func TestWorkloadMaterializationHandlerUsesArgoDeploymentSourceRelationships(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactID:   "fact-repo",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-service-edge-api",
					"name":     "service-edge-api",
				},
				ObservedAt: now,
			},
			{
				FactID:   "fact-file",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id": "repo-service-edge-api",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{
							map[string]any{
								"name":      "service-edge-api",
								"kind":      "Deployment",
								"namespace": "production",
							},
						},
					},
				},
				ObservedAt: now,
			},
		},
	}
	relationshipLoader := &stubResolvedRelationshipLoader{
		resolved: []relationships.ResolvedRelationship{
			{
				SourceRepoID:     "repo-service-edge-api",
				TargetRepoID:     "repo-deployment-kustomize",
				RelationshipType: relationships.RelDeploysFrom,
				Details: map[string]any{
					"evidence_kinds": []any{
						string(relationships.EvidenceKindArgoCDApplicationSetDeploySource),
					},
				},
			},
		},
	}

	executor := &recordingCypherExecutor{}
	materializer := workload.NewWorkloadMaterializer(executor)

	handler := WorkloadMaterializationHandler{
		FactLoader:     loader,
		ResolvedLoader: relationshipLoader,
		Materializer:   materializer,
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-deploy-source",
		ScopeID:         "scope-service-edge-api",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-service-edge-api"},
		RelatedScopeIDs: []string{"scope-service-edge-api"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	if relationshipLoader.calls != 1 {
		t.Fatalf("ResolvedLoader.GetResolvedRelationships calls = %d, want 1", relationshipLoader.calls)
	}
	if !containsRecordedCypher(executor.calls, "MERGE (i)-[rel:DEPLOYMENT_SOURCE]->(deployment_repo)") {
		t.Fatal("missing DEPLOYMENT_SOURCE MERGE cypher")
	}
	if !recordedCallContainsParam(executor.calls, "deployment_repo_id", "repo-deployment-kustomize") {
		t.Fatal("missing deployment_repo_id row for repo-deployment-kustomize")
	}
}

func TestWorkloadMaterializationHandlerSeedsRuntimeCandidateFromArgoDeploymentSource(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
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
				FactID:   "fact-repo-deploy",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-platform-deploy",
					"name":     "platform-deploy",
				},
				ObservedAt: now,
			},
			{
				FactID:   "fact-file",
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
			{
				FactID:   "fact-file-deploy",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-platform-deploy",
					"language":      "yaml",
					"relative_path": "overlays/production/application.yaml",
					"parsed_file_data": map[string]any{
						"argocd_applications": []any{
							map[string]any{"name": "edge-api"},
						},
					},
				},
				ObservedAt: now,
			},
		},
	}
	relationshipLoader := &stubResolvedRelationshipLoader{
		resolved: []relationships.ResolvedRelationship{
			{
				SourceRepoID:     "repo-platform-deploy",
				TargetRepoID:     "repo-edge-api",
				RelationshipType: relationships.RelDeploysFrom,
				Confidence:       0.96,
				Details: map[string]any{
					"evidence_kinds": []any{
						string(relationships.EvidenceKindArgoCDAppSource),
					},
				},
			},
		},
	}

	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:     loader,
		ResolvedLoader: relationshipLoader,
		Materializer:   workload.NewWorkloadMaterializer(executor),
	}

	candidates, deploymentEnvironments := workload.ExtractWorkloadCandidates(loader.envelopes)
	if got, want := deploymentEnvironments["repo-platform-deploy"], []string{"prod"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("deploymentEnvironments[repo-platform-deploy] = %v, want %v", got, want)
	}
	candidates = workload.ApplyResolvedDeploymentSources(candidates, relationshipLoader.resolved)
	if got, want := candidates[0].DeploymentRepoID, "repo-platform-deploy"; got != want {
		t.Fatalf("candidates[0].DeploymentRepoID = %q, want %q", got, want)
	}
	projection := workload.BuildProjectionRows(candidates, deploymentEnvironments)
	// One instance: edge-api inherits the deployment repo overlay environment.
	// The deployment repo itself stays provenance-only and must not materialize.
	if got := len(projection.InstanceRows); got != 1 {
		t.Fatalf("len(projection.InstanceRows) = %d, want 1", got)
	}
	if got := len(projection.DeploymentSourceRows); got != 1 {
		t.Fatalf("len(projection.DeploymentSourceRows) = %d, want 1", got)
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-runtime-argo",
		ScopeID:         "scope-edge-api",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-edge-api"},
		RelatedScopeIDs: []string{"scope-edge-api"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := result.CanonicalWrites; got == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	if !recordedCallContainsParam(executor.calls, "deployment_repo_id", "repo-platform-deploy") {
		t.Fatalf("missing deployment_repo_id row for repo-platform-deploy; calls=%#v", executor.calls)
	}
	if !recordedCallContainsParam(executor.calls, "materialization_confidence", "0.96") {
		t.Fatal("missing materialization_confidence row for seeded runtime candidate")
	}
}

func TestWorkloadMaterializationHandlerUsesKustomizeDeploymentSourceReversedDirection(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactID:   "fact-repo-app",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-my-api",
					"name":     "my-api",
				},
				ObservedAt: now,
			},
			{
				FactID:   "fact-repo-deploy",
				FactKind: "repository",
				Payload: map[string]any{
					"graph_id": "repo-helm-charts",
					"name":     "helm-charts",
				},
				ObservedAt: now,
			},
			{
				FactID:   "fact-file-app",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-my-api",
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
			{
				FactID:   "fact-file-deploy",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-helm-charts",
					"language":      "yaml",
					"relative_path": "overlays/production/my-api.yaml",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{
							map[string]any{"name": "my-api", "kind": "Deployment", "namespace": "apps"},
						},
					},
				},
				ObservedAt: now,
			},
		},
	}
	// Kustomize evidence: source=deploy_repo, target=app_repo (reversed from ArgoCD).
	relationshipLoader := &stubResolvedRelationshipLoader{
		resolved: []relationships.ResolvedRelationship{
			{
				SourceRepoID:     "repo-helm-charts",
				TargetRepoID:     "repo-my-api",
				RelationshipType: relationships.RelDeploysFrom,
				Confidence:       0.90,
				Details: map[string]any{
					"evidence_kinds": []any{
						string(relationships.EvidenceKindKustomizeResource),
					},
				},
			},
		},
	}

	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:     loader,
		ResolvedLoader: relationshipLoader,
		Materializer:   workload.NewWorkloadMaterializer(executor),
	}

	intent := reducercontract.Intent{
		IntentID:     "intent-kustomize-deploy",
		ScopeID:      "scope-my-api",
		GenerationID: "gen-1",
		SourceSystem: "git",
		Domain:       reducercontract.DomainWorkloadMaterialization,
		Cause:        "facts projected",
		EntityKeys:   []string{"repo-my-api"},
		EnqueuedAt:   now,
		AvailableAt:  now,
		Status:       reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	// Verify my-api candidate got DeploymentRepoID = helm-charts (reversed direction).
	if !recordedCallContainsParam(executor.calls, "deployment_repo_id", "repo-helm-charts") {
		t.Fatal("missing deployment_repo_id=repo-helm-charts; Kustomize direction reversal failed")
	}
}

func TestWorkloadMaterializationHandlerSkipsUtilityOnlyCandidate(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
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
				FactID:   "fact-file",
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
		},
	}
	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:   loader,
		Materializer: workload.NewWorkloadMaterializer(executor),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-utility",
		ScopeID:         "scope-automation",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-automation"},
		RelatedScopeIDs: []string{"scope-automation"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := result.CanonicalWrites; got != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 for utility-only candidate", got)
	}
	// No workload is written. The only statements are the #7285 stale-edge
	// retracts: a full generation whose repository has no materializable
	// workload keeps none of this domain's DEFINES / EXPOSES_ENDPOINT edges.
	for _, call := range executor.calls {
		if !strings.Contains(call.cypher, "DELETE rel") || strings.Contains(call.cypher, "MERGE") {
			t.Fatalf("utility-only candidate wrote %q, want only stale-edge retracts", call.cypher)
		}
	}
	if got := len(executor.calls); got != 2 {
		t.Fatalf("len(executor.calls) = %d, want 2 stale-edge retracts", got)
	}
}

func TestWorkloadMaterializationHandlerUsesPreCorrelatedInputLoader(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	inputLoader := &stubWorkloadProjectionInputLoader{
		candidates: []workload.WorkloadCandidate{
			{
				RepoID:           "repo-precorrelated",
				RepoName:         "precorrelated-service",
				ResourceKinds:    []string{"deployment"},
				Namespaces:       []string{"production"},
				DeploymentRepoID: "repo-payments",
				Classification:   "service",
				Confidence:       0.97,
				Provenance:       []string{"argocd_application_source"},
			},
		},
		deploymentEnvironments: map[string][]string{
			"repo-payments": {"production"},
		},
	}
	factLoader := &stubFactLoader{}
	executor := &recordingCypherExecutor{}

	handler := WorkloadMaterializationHandler{
		FactLoader:   factLoader,
		InputLoader:  inputLoader,
		Materializer: workload.NewWorkloadMaterializer(executor),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-precorrelated",
		ScopeID:         "scope-precorrelated",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "precorrelated inputs ready",
		EntityKeys:      []string{"repo-precorrelated"},
		RelatedScopeIDs: []string{"scope-precorrelated"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	if inputLoader.calls != 1 {
		t.Fatalf("InputLoader calls = %d, want 1", inputLoader.calls)
	}
	// Pre-correlated inputs skip the full fact load. The single read is the
	// #7285 repository-kind read that gates the stale-edge retract.
	if factLoader.calls != 1 {
		t.Fatalf("FactLoader calls = %d, want 1 (repository facts only) when pre-correlated inputs are provided", factLoader.calls)
	}
	if !recordedCallContainsParam(executor.calls, "deployment_repo_id", "repo-payments") {
		t.Fatal("missing deployment_repo_id row for repo-payments")
	}
}

func TestWorkloadMaterializationHandlerWritesProvisionedInfrastructureRuntimePlatforms(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	inputLoader := &stubWorkloadProjectionInputLoader{
		candidates: []workload.WorkloadCandidate{
			{
				RepoID:              "repo-service",
				RepoName:            "service-api",
				ProvisioningRepoIDs: []string{"repo-infra"},
				ProvisioningEvidenceKinds: map[string][]string{
					"repo-infra": {family.TerraformPlatformEvidenceKind("ecs", "cluster")},
				},
				Classification: "service",
				Confidence:     0.96,
				Provenance:     []string{"dockerfile_runtime"},
			},
		},
		deploymentEnvironments: map[string][]string{
			"repo-infra": {"prod"},
		},
	}
	platformLookup := &stubInfrastructurePlatformLookup{
		platforms: map[string][]reducercloud.InfrastructurePlatformRow{
			"repo-infra": {
				{
					RepoID:           "repo-infra",
					PlatformID:       "platform:ecs:aws:cluster/runtime-main:none:none",
					PlatformName:     "runtime-main",
					PlatformKind:     "ecs",
					PlatformProvider: "aws",
					PlatformLocator:  "cluster/runtime-main",
				},
			},
		},
	}
	executor := &recordingCypherExecutor{}
	handler := WorkloadMaterializationHandler{
		FactLoader:                   &stubFactLoader{},
		InputLoader:                  inputLoader,
		InfrastructurePlatformLookup: platformLookup,
		Materializer:                 workload.NewWorkloadMaterializer(executor),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-infra-platform",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "replay after infrastructure platform",
		EntityKeys:      []string{"repo-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites == 0 {
		t.Fatal("CanonicalWrites = 0, want > 0")
	}
	if got, want := platformLookup.repoIDs, []string{"repo-infra"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("platform lookup repoIDs = %v, want %v", got, want)
	}
	if !recordedCallContainsParam(executor.calls, "platform_kind", "ecs") {
		t.Fatal("missing ecs runtime platform row")
	}
	if !recordedCallContainsParam(executor.calls, "platform_id", "platform:ecs:aws:cluster/runtime-main:none:none") {
		t.Fatal("missing provisioned infrastructure platform id")
	}
}

func TestWorkloadMaterializationHandlerRejectsMissingDomain(t *testing.T) {
	t.Parallel()

	handler := WorkloadMaterializationHandler{
		FactLoader:   &stubFactLoader{},
		Materializer: workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-3",
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "wrong domain",
		EntityKeys:      []string{"repo-a"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      time.Now().UTC(),
		AvailableAt:     time.Now().UTC(),
		Status:          reducercontract.IntentStatusPending,
	}

	_, err := handler.Handle(context.Background(), intent)
	if err == nil {
		t.Fatal("Handle() expected error for wrong domain")
	}
}

func TestWorkloadMaterializationHandlerRequiresFactLoader(t *testing.T) {
	t.Parallel()

	handler := WorkloadMaterializationHandler{
		Materializer: workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-4",
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-a"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      time.Now().UTC(),
		AvailableAt:     time.Now().UTC(),
		Status:          reducercontract.IntentStatusPending,
	}

	_, err := handler.Handle(context.Background(), intent)
	if err == nil {
		t.Fatal("Handle() expected error for missing FactLoader")
	}
}

// -- test fakes --

type stubFactLoader struct {
	envelopes []facts.Envelope
	calls     int
	// mayHoldCandidates backs the #9697 candidate-precondition probe: false
	// (the default) keeps every existing test on the load-then-gate path,
	// true lets pre-gate tests exercise the shed-the-bulk-load branch.
	mayHoldCandidates bool
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

func (f *stubFactLoader) ScopeMayHoldWorkloadCandidates(
	_ context.Context,
	_, _ string,
) (bool, error) {
	return f.mayHoldCandidates, nil
}

type stubResolvedRelationshipLoader struct {
	resolved     []relationships.ResolvedRelationship
	repoResolved []relationships.ResolvedRelationship
	calls        int
	repoCalls    int
	repoIDs      []string
}

func (f *stubResolvedRelationshipLoader) GetResolvedRelationships(
	_ context.Context,
	_ string,
) ([]relationships.ResolvedRelationship, error) {
	f.calls++
	return f.resolved, nil
}

func (f *stubResolvedRelationshipLoader) GetResolvedRelationshipsForRepos(
	_ context.Context,
	repoIDs []string,
) ([]relationships.ResolvedRelationship, error) {
	f.repoCalls++
	f.repoIDs = append([]string(nil), repoIDs...)
	return f.repoResolved, nil
}

type stubWorkloadProjectionInputLoader struct {
	candidates             []workload.WorkloadCandidate
	deploymentEnvironments map[string][]string
	err                    error
	calls                  int
}

func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionInputs(
	_ context.Context,
	_ reducercontract.Intent,
) ([]workload.WorkloadCandidate, map[string][]string, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.candidates, f.deploymentEnvironments, nil
}

// LoadWorkloadProjectionScopeInputs models a loader whose scope generation
// admits exactly its candidates, as an intent without entity keys sees it.
func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionScopeInputs(
	ctx context.Context,
	intent reducercontract.Intent,
) (workload.WorkloadProjectionInputs, error) {
	candidates, deploymentEnvironments, err := f.LoadWorkloadProjectionInputs(ctx, intent)
	return workload.WorkloadProjectionInputs{
		Candidates:             candidates,
		ScopeCandidates:        candidates,
		DeploymentEnvironments: deploymentEnvironments,
	}, err
}

type stubInfrastructurePlatformLookup struct {
	platforms map[string][]reducercloud.InfrastructurePlatformRow
	repoIDs   []string
	err       error
}

func (f *stubInfrastructurePlatformLookup) ListProvisionedPlatforms(
	_ context.Context,
	repoIDs []string,
) (map[string][]reducercloud.InfrastructurePlatformRow, error) {
	f.repoIDs = append([]string(nil), repoIDs...)
	if f.err != nil {
		return nil, f.err
	}
	result := make(map[string][]reducercloud.InfrastructurePlatformRow)
	for _, repoID := range repoIDs {
		result[repoID] = append([]reducercloud.InfrastructurePlatformRow(nil), f.platforms[repoID]...)
	}
	return result, nil
}

type recordingCypherExecutor struct {
	calls []recordedCypherCall
}

type recordedCypherCall struct {
	cypher string
	params map[string]any
}

func (r *recordingCypherExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	r.calls = append(r.calls, recordedCypherCall{cypher: stmt.Cypher, params: stmt.Parameters})
	return nil
}

func (r *recordingCypherExecutor) ExecuteGroup(
	ctx context.Context,
	statements []contractwrite.Statement,
) error {
	for _, statement := range statements {
		if err := r.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func TestWorkloadMaterializationHandlerFactLoaderError(t *testing.T) {
	t.Parallel()

	loader := &errorFactLoader{err: fmt.Errorf("db connection failed")}
	handler := WorkloadMaterializationHandler{
		FactLoader:   loader,
		Materializer: workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-5",
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-a"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      time.Now().UTC(),
		AvailableAt:     time.Now().UTC(),
		Status:          reducercontract.IntentStatusPending,
	}

	_, err := handler.Handle(context.Background(), intent)
	if err == nil {
		t.Fatal("Handle() expected error from FactLoader")
	}
}

type errorFactLoader struct {
	err error
}

func (f *errorFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, f.err
}

func containsRecordedCypher(calls []recordedCypherCall, fragment string) bool {
	for _, call := range calls {
		if strings.Contains(call.cypher, fragment) {
			return true
		}
	}
	return false
}

func recordedCallContainsParam(calls []recordedCypherCall, key, want string) bool {
	for _, call := range calls {
		rows, ok := call.params["rows"].([]map[string]any)
		if !ok {
			continue
		}
		for _, row := range rows {
			if fmt.Sprint(row[key]) == want {
				return true
			}
		}
	}
	return false
}
