// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func ciRun(runID, repo string, token int64) facts.Envelope {
	return ownFact(facts.CICDRunFactKind, "run-"+runID+"-"+repo, token, map[string]any{
		"provider": "github_actions", "run_id": runID, "run_attempt": "1",
		"repository_id": repo, "commit_sha": "abc", "status": "completed",
	})
}

func ciDeployment(deploymentID, repo, environment string, token int64) facts.Envelope {
	return ownFact(facts.CICDDeploymentEventFactKind, "dep-"+deploymentID+"-"+environment, token, map[string]any{
		"provider": "github_actions", "deployment_id": deploymentID, "repository_id": repo,
		"environment": environment, "sha": "abc", "description": "free text must not land",
	})
}

func nodesByID(nodes []Node) map[string]Node {
	out := map[string]Node{}
	for _, n := range nodes {
		out[n.ID] = n
	}
	return out
}

func TestBuildCICDGraphPositiveExactEdges(t *testing.T) {
	write, stats := BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{ciRun("100", "repo-api", 1), ciDeployment("9", "repo-api", "production", 1)},
		RunImages: []RunImage{
			{Provider: "github_actions", RunID: "100", RunAttempt: "1", Digest: digestB},
			{Provider: "github_actions", RunID: "100", Digest: digestA},
			{Provider: "github_actions", RunID: "100", Digest: digestA},
		},
	})
	byID := nodesByID(write.Nodes)
	run := byID[RunNodeID("github_actions", "100", "1")]
	wantRun := []Edge{
		{Type: RelRunsPipeline, TargetLabel: AnchorRepository, TargetKey: "repo-api"},
		{Type: RelProducesImage, TargetLabel: AnchorContainerImage, TargetKey: digestA},
		{Type: RelProducesImage, TargetLabel: AnchorContainerImage, TargetKey: digestB},
	}
	if !reflect.DeepEqual(run.Edges, wantRun) {
		t.Fatalf("run edges = %#v", run.Edges)
	}
	dep := byID[DeploymentNodeID("github_actions", "9")]
	wantDep := []Edge{
		{Type: RelRunsPipeline, TargetLabel: AnchorRepository, TargetKey: "repo-api"},
		{Type: RelDeployedToEnvironment, TargetLabel: AnchorEnvironment, TargetKey: "production"},
	}
	if !reflect.DeepEqual(dep.Edges, wantDep) {
		t.Fatalf("deployment edges = %#v", dep.Edges)
	}
	if _, leaked := dep.Properties["description"]; leaked {
		t.Fatal("deployment description must not be a node property")
	}
	if stats.Edges != 5 || stats.AmbiguousSkipped != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestBuildCICDGraphFailsClosed(t *testing.T) {
	write, stats := BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{ciRun("100", "", 1), ciDeployment("9", "", "", 1)},
		RunImages: []RunImage{
			{Provider: "github_actions", RunID: "100", Digest: "registry.example/app:latest"},
			{Provider: "github_actions", RunID: "100", Digest: ""},
			{Provider: "github_actions", RunID: "999", Digest: digestA},
		},
	})
	if len(write.Nodes) != 2 || stats.Edges != 0 {
		t.Fatalf("want two edgeless nodes, got %#v stats %#v", write.Nodes, stats)
	}
	for _, n := range write.Nodes {
		if len(n.Edges) != 0 {
			t.Fatalf("node %s edges = %#v", n.ID, n.Edges)
		}
	}
}

func TestBuildCICDGraphEqualFenceConflictDropsEdge(t *testing.T) {
	write, stats := BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{
			ciRun("100", "repo-api", 1), ciRun("100", "repo-web", 1),
			ciDeployment("9", "repo-api", "production", 1), ciDeployment("9", "repo-api", "staging", 1),
		},
	})
	byID := nodesByID(write.Nodes)
	if edges := byID[RunNodeID("github_actions", "100", "1")].Edges; len(edges) != 0 {
		t.Fatalf("conflicting run repository must drop the edge: %#v", edges)
	}
	want := []Edge{{Type: RelRunsPipeline, TargetLabel: AnchorRepository, TargetKey: "repo-api"}}
	if edges := byID[DeploymentNodeID("github_actions", "9")].Edges; !reflect.DeepEqual(edges, want) {
		t.Fatalf("conflicting environment must drop only that edge: %#v", edges)
	}
	if stats.AmbiguousSkipped != 2 {
		t.Fatalf("stats = %#v", stats)
	}

	// A strictly newer fence is not ambiguous: it wins.
	write, stats = BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{ciRun("100", "repo-api", 1), ciRun("100", "repo-web", 2)},
	})
	want = []Edge{{Type: RelRunsPipeline, TargetLabel: AnchorRepository, TargetKey: "repo-web"}}
	if !reflect.DeepEqual(write.Nodes[0].Edges, want) || stats.AmbiguousSkipped != 0 {
		t.Fatalf("newer fence must win: %#v %#v", write.Nodes[0].Edges, stats)
	}
}

func TestBuildCICDGraphTombstonesSnapshotAndScope(t *testing.T) {
	tomb := ciRun("100", "repo-api", 1)
	tomb.IsTombstone = true
	tomb.Payload = map[string]any{"provider": "github_actions", "run_id": "100"}
	foreign := ciRun("200", "repo-api", 1)
	foreign.ScopeID = "scope-other"
	snapshot := ciRun("300", "repo-api", 1)
	snapshot.GenerationID = "gen-0"
	foreignSnapshot := ciRun("400", "repo-api", 1)
	foreignSnapshot.ScopeID = "scope-other"

	write, _ := BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:     []facts.Envelope{ciRun("100", "repo-api", 1), tomb, foreign},
		PatchSnapshot: []facts.Envelope{snapshot, foreignSnapshot},
		RunImages:     []RunImage{{Provider: "github_actions", RunID: "300", RunAttempt: "1", Digest: digestA}},
	})
	wantDel := []Deletion{{Label: LabelCIRun, ID: RunNodeID("github_actions", "100", ""), Fence: Fence{GenerationID: testGen, Token: 1, ObservedAt: t0}}}
	if !reflect.DeepEqual(write.Deletions, wantDel) {
		t.Fatalf("deletions = %#v", write.Deletions)
	}
	if len(write.Nodes) != 1 || write.Nodes[0].ID != RunNodeID("github_actions", "300", "1") {
		t.Fatalf("only the same-scope snapshot run projects: %#v", write.Nodes)
	}
	if len(write.Nodes[0].Edges) != 2 {
		t.Fatalf("snapshot run must carry the delta image edge: %#v", write.Nodes[0].Edges)
	}
}
