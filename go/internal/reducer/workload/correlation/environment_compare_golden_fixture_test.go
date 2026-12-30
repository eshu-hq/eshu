// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

func TestGoldenDeployableFixtureMaterializesTwoCanonicalEnvironments(t *testing.T) {
	t.Parallel()

	fixtureRoot := filepath.Join("..", "..", "..", "..", "..", "tests", "fixtures", "ecosystems")
	deployRoot := filepath.Join(fixtureRoot, "deployable-config")
	sourceRoot := filepath.Join(fixtureRoot, "deployable-source")

	parse := func(recordedName, repoRoot, relativePath string) map[string]any {
		t.Helper()
		return recorded.LoadFileFromSource(
			t,
			filepath.Join("..", "..", "testdata", "recorded", recordedName),
			filepath.Join(repoRoot, relativePath),
		).Payload
	}

	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "golden-repo-deployable-source",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-deployable-source",
				"name":     "deployable-source",
			},
			ObservedAt: now,
		},
		{
			FactID:   "golden-repo-deployable-config",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-deployable-config",
				"name":     "deployable-config",
			},
			ObservedAt: now,
		},
		goldenFixtureFileEnvelope(
			"golden-source-dockerfile",
			"repo-deployable-source",
			"Dockerfile",
			"dockerfile",
			parse("env_compare_dockerfile.fixture.json", sourceRoot, "Dockerfile"),
			now,
		),
		goldenFixtureFileEnvelope(
			"golden-config-production",
			"repo-deployable-config",
			"application.yaml",
			"yaml",
			parse("env_compare_application_prod.fixture.json", deployRoot, "application.yaml"),
			now,
		),
		goldenFixtureFileEnvelope(
			"golden-config-stage",
			"repo-deployable-config",
			"application-stage.yaml",
			"yaml",
			parse("env_compare_application_stage.fixture.json", deployRoot, "application-stage.yaml"),
			now,
		),
		{
			FactID:   "golden-config-adjacent-unknown",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-deployable-config",
				"relative_path": "application-adjacent.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{map[string]any{
						"name":           "deployable-source-adjacent",
						"dest_namespace": "payments-team",
					}},
				},
			},
			ObservedAt: now,
		},
	}

	candidates, deploymentEnvironments := workload.ExtractWorkloadCandidates(envelopes)
	if got, want := deploymentEnvironments["repo-deployable-config"], []string{"prod", "stage"}; !slices.Equal(got, want) {
		t.Fatalf("deployment environments = %v, want %v", got, want)
	}

	resolved := []relationships.ResolvedRelationship{{
		// Production Argo Application evidence originates in the repository
		// containing the Application and points at the deployed repository.
		SourceRepoID:     "repo-deployable-config",
		TargetRepoID:     "repo-deployable-source",
		RelationshipType: relationships.RelDeploysFrom,
		Confidence:       0.96,
		Details: map[string]any{
			"evidence_kinds": []any{string(relationships.EvidenceKindArgoCDAppSource)},
		},
	}}
	candidates = workload.ApplyResolvedDeploymentSources(candidates, resolved)
	var sourceCandidate workload.WorkloadCandidate
	for _, candidate := range candidates {
		if candidate.RepoID == "repo-deployable-source" {
			sourceCandidate = candidate
			break
		}
	}
	if sourceCandidate.RepoID == "" {
		t.Fatal("deployable-source candidate was not admitted")
	}
	if got, want := sourceCandidate.Classification, "service"; got != want {
		t.Fatalf("candidate classification = %q, want %q", got, want)
	}
	if got, want := sourceCandidate.DeploymentRepoID, "repo-deployable-config"; got != want {
		t.Fatalf("candidate deployment repo = %q, want %q", got, want)
	}

	projection := workload.BuildProjectionRows([]workload.WorkloadCandidate{sourceCandidate}, deploymentEnvironments)
	if got, want := len(projection.InstanceRows), 2; got != want {
		t.Fatalf("instance rows = %d, want %d", got, want)
	}
	instanceIDs := []string{projection.InstanceRows[0].InstanceID, projection.InstanceRows[1].InstanceID}
	slices.Sort(instanceIDs)
	if want := []string{
		"workload-instance:repo-deployable-source:deployable-source:prod",
		"workload-instance:repo-deployable-source:deployable-source:stage",
	}; !slices.Equal(instanceIDs, want) {
		t.Fatalf("instance IDs = %v, want %v", instanceIDs, want)
	}

	executor := &fakeNeo4jExecutor{}
	materialized, err := workload.NewWorkloadMaterializer(executor).Materialize(context.Background(), projection)
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if got, want := materialized.InstancesWritten, 2; got != want {
		t.Fatalf("InstancesWritten = %d, want %d", got, want)
	}
	for environment, instanceID := range map[string]string{
		"prod":  "workload-instance:repo-deployable-source:deployable-source:prod",
		"stage": "workload-instance:repo-deployable-source:deployable-source:stage",
	} {
		if !fakeCallContainsRow(executor.calls, "MERGE (i:WorkloadInstance {id: row.instance_id})", map[string]any{
			"instance_id": instanceID,
			"workload_id": "workload:repo-deployable-source:deployable-source",
			"environment": environment,
		}) {
			t.Errorf("WorkloadInstance graph upsert missing %q in %q", instanceID, environment)
		}
		if !fakeCallContainsRow(executor.calls, ":INSTANCE_OF]", map[string]any{
			"instance_id": instanceID,
			"workload_id": "workload:repo-deployable-source:deployable-source",
		}) {
			t.Errorf("INSTANCE_OF graph upsert missing %q -> workload:repo-deployable-source:deployable-source", instanceID)
		}
		if !fakeCallContainsRow(executor.calls, ":DEPLOYMENT_SOURCE]", map[string]any{
			"instance_id":        instanceID,
			"deployment_repo_id": "repo-deployable-config",
		}) {
			t.Errorf("DEPLOYMENT_SOURCE graph upsert missing %q -> repo-deployable-config", instanceID)
		}
	}
}

func goldenFixtureFileEnvelope(
	factID string,
	repoID string,
	relativePath string,
	language string,
	parsed map[string]any,
	observedAt time.Time,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: "file",
		Payload: map[string]any{
			"repo_id":          repoID,
			"relative_path":    relativePath,
			"language":         language,
			"parsed_file_data": parsed,
		},
		ObservedAt: observedAt,
	}
}

func fakeCallContainsRow(calls []fakeExecutorCall, cypher string, want map[string]any) bool {
	for _, call := range calls {
		if !strings.Contains(call.Cypher, cypher) {
			continue
		}
		rows, _ := call.Parameters["rows"].([]map[string]any)
		for _, row := range rows {
			matches := true
			for key, value := range want {
				if row[key] != value {
					matches = false
					break
				}
			}
			if matches {
				return true
			}
		}
	}
	return false
}
