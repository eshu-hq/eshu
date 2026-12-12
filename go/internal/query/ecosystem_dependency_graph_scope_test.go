// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestGetEcosystemDependencyGraphPlatformScopeIsDataDriven proves the
// platform selection is built from entity labels and platform verbs, never
// from repository names.
func TestGetEcosystemDependencyGraphPlatformScopeIsDataDriven(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?scope=platform&include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(reader.calls) == 0 {
		t.Fatal("platform scope issued no graph read")
	}
	repoCypher := reader.calls[0].cypher
	for _, want := range []string{"CrossplaneXRD", "REPO_CONTAINS", "USES_MODULE", "DEPLOYS_FROM", "SATISFIED_BY"} {
		// SATISFIED_BY platform evidence arrives through the edge reads and
		// the CrossplaneXRD label branch, so only require it across all calls.
		found := false
		for _, call := range reader.calls {
			if strings.Contains(call.cypher, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("platform read missing %q evidence in any statement", want)
		}
	}
	for _, forbidden := range []string{"terraform-stack-app", "terraform-modules-aws", "secret-app"} {
		if strings.Contains(repoCypher, forbidden) {
			t.Fatalf("platform Cypher hardcodes repository name %q: %s", forbidden, repoCypher)
		}
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	if got := data["scope"]; got != "platform" {
		t.Fatalf("scope = %v, want platform", got)
	}
}

// TestGetEcosystemDependencyGraphSatisfiedByEdgeUsesCrossplaneTool proves a
// Crossplane claim in one repository satisfied by an XRD in another surfaces
// as a SATISFIED_BY edge with the crossplane source tool, and admits both
// endpoint repositories under the connected scope.
func TestGetEcosystemDependencyGraphSatisfiedByEdgeUsesCrossplaneTool(t *testing.T) {
	t.Parallel()
	reader := &ecosystemDependencyGraphFakeReader{
		repos: []map[string]any{},
		edges: []map[string]any{
			{
				"source_id": "repository:acme/app-claims", "source_name": "app-claims", "source_slug": "acme/app-claims",
				"target_id": "repository:acme/platform-xrds", "target_name": "platform-xrds", "target_slug": "acme/platform-xrds",
				"verb": "SATISFIED_BY", "source_tool": "",
			},
		},
	}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	if len(repos) != 2 {
		t.Fatalf("repositories = %d, want both SATISFIED_BY endpoints; data=%v", len(repos), data)
	}
	var claims map[string]any
	for _, raw := range repos {
		repo, _ := raw.(map[string]any)
		if repo["name"] == "app-claims" {
			claims = repo
		}
	}
	if claims == nil {
		t.Fatal("app-claims missing from connected graph")
	}
	edges, _ := claims["edges"].([]any)
	if len(edges) != 1 {
		t.Fatalf("edges = %v, want the SATISFIED_BY edge", edges)
	}
	edge, _ := edges[0].(map[string]any)
	if edge["verb"] != "SATISFIED_BY" || edge["source_tool"] != "crossplane" || edge["target"] != "platform-xrds" {
		t.Fatalf("edge = %v, want SATISFIED_BY via crossplane to platform-xrds", edge)
	}
}

// BenchmarkEcosystemDependencyGraphAssembly350 measures the pure assembly
// step at a 350-repository fleet scale: 350 repositories, three outgoing
// edges each, and a loaded summary for every repository.
func BenchmarkEcosystemDependencyGraphAssembly350(b *testing.B) {
	repos := make([]ecosystemRepoRow, 0, 350)
	edges := make([]ecosystemEdgeRow, 0, 350*3)
	summaries := make(map[string]RepositoryContentCoverage, 350)
	for i := 0; i < 350; i++ {
		id := fmt.Sprintf("repository:acme/repo-%03d", i)
		name := fmt.Sprintf("repo-%03d", i)
		repos = append(repos, ecosystemRepoRow{ID: id, Name: name, RepoSlug: "acme/" + name})
		summaries[id] = RepositoryContentCoverage{
			Available:   true,
			FileCount:   40 + i,
			EntityCount: 500 + i,
			Languages: []RepositoryLanguageCount{
				{Language: "yaml", FileCount: 9},
				{Language: "hcl", FileCount: 31},
			},
			EntityTypes: []RepositoryEntityTypeCount{
				{EntityType: "TerraformResource", Count: 300},
				{EntityType: "TerraformModule", Count: 120},
				{EntityType: "K8sResource", Count: 80},
			},
		}
		for k := 1; k <= 3; k++ {
			target := (i + k) % 350
			edges = append(edges, ecosystemEdgeRow{
				SourceID:   id,
				SourceName: name,
				TargetID:   fmt.Sprintf("repository:acme/repo-%03d", target),
				TargetName: fmt.Sprintf("repo-%03d", target),
				Verb:       "USES_MODULE",
				SourceTool: "terraform",
			})
		}
	}
	now := time.Now().UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		response := assembleEcosystemDependencyGraph(repos, edges, summaries, true, ecosystemScopeConnected, false, now)
		if response.TotalRepos != 350 {
			b.Fatalf("TotalRepos = %d, want 350", response.TotalRepos)
		}
	}
}
