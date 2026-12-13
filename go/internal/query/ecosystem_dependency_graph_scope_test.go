// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		// The connected repository read now selects SATISFIED_BY endpoints
		// itself, so the fake returns both endpoint repositories.
		repos: []map[string]any{
			{"id": "repository:acme/app-claims", "name": "app-claims", "repo_slug": "acme/app-claims"},
			{"id": "repository:acme/platform-xrds", "name": "platform-xrds", "repo_slug": "acme/platform-xrds"},
		},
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

// TestAssembleEcosystemDependencyGraphEmitsCanonicalIDs proves assembly
// emits the canonical repository id and edge target_id even when two
// targets share a display name and when the display target falls back
// from the slug (empty target name) or from the id itself.
func TestAssembleEcosystemDependencyGraphEmitsCanonicalIDs(t *testing.T) {
	t.Parallel()
	repos := []ecosystemRepoRow{
		{ID: "repository:acme/app", Name: "app", RepoSlug: "acme/app"},
		{ID: "repository:acme/shared", Name: "shared", RepoSlug: "acme/shared"},
		{ID: "repository:other/shared", Name: "shared", RepoSlug: "other/shared"},
		{ID: "repository:acme/slug-only", Name: "slug-only", RepoSlug: "acme/slug-only"},
	}
	edges := []ecosystemEdgeRow{
		{SourceID: "repository:acme/app", TargetID: "repository:acme/shared", TargetName: "shared", TargetSlug: "acme/shared", Verb: "USES_MODULE", SourceTool: "terraform"},
		{SourceID: "repository:acme/app", TargetID: "repository:other/shared", TargetName: "shared", TargetSlug: "other/shared", Verb: "USES_MODULE", SourceTool: "terraform"},
		{SourceID: "repository:acme/app", TargetID: "repository:acme/slug-only", TargetName: "", TargetSlug: "acme/slug-only", Verb: "DEPENDS_ON", SourceTool: "gomod"},
	}
	resp := assembleEcosystemDependencyGraph(repos, edges, nil, false, true, ecosystemScopeConnected, false, time.Unix(0, 0).UTC())
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var decoded struct {
		Repositories []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Edges []struct {
				Target   string `json:"target"`
				TargetID string `json:"target_id"`
			} `json:"edges"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(decoded.Repositories) != 4 {
		t.Fatalf("repositories = %d, want 4", len(decoded.Repositories))
	}
	byID := map[string]int{}
	for i, repo := range decoded.Repositories {
		if repo.ID == "" {
			t.Fatalf("repository %q missing canonical id in %s", repo.Name, raw)
		}
		byID[repo.ID] = i
	}
	for _, want := range []string{"repository:acme/app", "repository:acme/shared", "repository:other/shared", "repository:acme/slug-only"} {
		if _, ok := byID[want]; !ok {
			t.Fatalf("missing repository id %q in %s", want, raw)
		}
	}
	app := decoded.Repositories[byID["repository:acme/app"]]
	if len(app.Edges) != 3 {
		t.Fatalf("app edges = %v, want 3", app.Edges)
	}
	gotTargets := map[string]string{}
	for _, edge := range app.Edges {
		gotTargets[edge.TargetID] = edge.Target
	}
	wantTargets := map[string]string{
		"repository:acme/shared":    "shared",
		"repository:other/shared":   "shared",
		"repository:acme/slug-only": "slug-only",
	}
	for id, want := range wantTargets {
		if gotTargets[id] != want {
			t.Fatalf("edge target_id %q -> target %q, want %q (edges=%v)", id, gotTargets[id], want, app.Edges)
		}
	}
	if got := decoded.Repositories[byID["repository:other/shared"]].ID; got != "repository:other/shared" {
		t.Fatalf("shared-name repository id = %q, want repository:other/shared", got)
	}
}

// serveEcosystemDependencyGraphEnveloped serves the route with the envelope
// Accept header so WriteSuccess emits the {data, truth} envelope.
func serveEcosystemDependencyGraphEnveloped(t *testing.T, handler *InfraHandler, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// decodeEcosystemDependencyGraphTruth extracts the truth envelope sibling of
// the data payload so tests can pin the route's own truth wording.
func decodeEcosystemDependencyGraphTruth(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var envelope struct {
		Truth map[string]any `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode truth envelope: %v; body=%s", err, rec.Body.String())
	}
	if envelope.Truth == nil {
		t.Fatalf("response carries no truth envelope; body=%s", rec.Body.String())
	}
	return envelope.Truth
}

// TestGetEcosystemDependencyGraphIncludeSummariesFalseSkipsStore proves with a
// counting store that include_summaries=false never calls Postgres, rather
// than merely hiding summary fields during assembly.
func TestGetEcosystemDependencyGraphIncludeSummariesFalseSkipsStore(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	summaries := &ecosystemSummaryFakeStore{coverages: map[string]RepositoryContentCoverage{}}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader, EcosystemSummaries: summaries}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if summaries.calls != 0 {
		t.Fatalf("summary calls = %d, want 0 with include_summaries=false", summaries.calls)
	}
}

// TestGetEcosystemDependencyGraphScopedGrantBindsAcrossScopes proves the
// platform and all scopes bind the caller grant in the graph read, like the
// connected scope, and that the edge reads anchor on the selected repo ids.
func TestGetEcosystemDependencyGraphScopedGrantBindsAcrossScopes(t *testing.T) {
	t.Parallel()
	granted := []string{
		"repository:acme/terraform-modules-aws",
		"repository:acme/terraform-stack-app",
	}
	for _, scope := range []string{"connected", "platform", "all"} {
		reader := ecosystemDependencyGraphFixture()
		handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
		rec := serveEcosystemDependencyGraphScoped(t, handler,
			"/api/v0/ecosystem/dependency-graph?scope="+scope+"&include_summaries=false",
			AuthContext{Mode: AuthModeScoped, TenantID: "tenant-acme", AllowedRepositoryIDs: granted})
		if rec.Code != http.StatusOK {
			t.Fatalf("scope=%s: status = %d, want 200; body=%s", scope, rec.Code, rec.Body.String())
		}
		if len(reader.calls) == 0 {
			t.Fatalf("scope=%s: no graph reads", scope)
		}
		repoCypher := reader.calls[0].cypher
		rGrantIdx := strings.Index(repoCypher, "r.id IN $allowed_repository_ids")
		if rGrantIdx < 0 {
			t.Fatalf("scope=%s: repo Cypher missing r.id IN $allowed_repository_ids: %s", scope, repoCypher)
		}
		if existsIdx := strings.Index(repoCypher, "EXISTS {"); existsIdx >= 0 && rGrantIdx > existsIdx {
			t.Fatalf("scope=%s: repo grant must bind before EXISTS {: %s", scope, repoCypher)
		}
		for _, call := range reader.calls {
			if !strings.Contains(call.cypher, "$allowed_repository_ids") {
				t.Fatalf("scope=%s: Cypher missing $allowed_repository_ids: %s", scope, call.cypher)
			}
		}
		for _, call := range reader.calls[1:] {
			if strings.Contains(call.cypher, "count(r) AS total_count") {
				continue
			}
			if !strings.Contains(call.cypher, "src.id IN $repo_ids") {
				t.Fatalf("scope=%s: edge Cypher not anchored on selected repositories: %s", scope, call.cypher)
			}
		}
		data := decodeEcosystemDependencyGraph(t, rec)
		repos, _ := data["repositories"].([]any)
		for _, raw := range repos {
			repo, _ := raw.(map[string]any)
			if repo["name"] == "secret-app" {
				t.Fatalf("scope=%s: cross-tenant repository leaked: %v", scope, data)
			}
		}
	}
}

// TestGetEcosystemDependencyGraphPlatformCypherAnchorsOnRepository proves the
// platform selection anchors on the Repository node with EXISTS subqueries,
// so it streams one row per repository instead of one row per entity.
func TestGetEcosystemDependencyGraphPlatformCypherAnchorsOnRepository(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraphScoped(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=platform&include_summaries=false",
		AuthContext{Mode: AuthModeScoped, TenantID: "tenant-acme", AllowedRepositoryIDs: []string{"repository:acme/terraform-stack-app"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	cypher := reader.calls[0].cypher
	if !strings.HasPrefix(cypher, "MATCH (r:Repository)") {
		t.Fatalf("platform Cypher must anchor on MATCH (r:Repository): %s", cypher)
	}
	if strings.Contains(cypher, "UNION") {
		t.Fatalf("platform Cypher must not use entity-expanding UNION branches: %s", cypher)
	}
	if !strings.Contains(cypher, "EXISTS {") {
		t.Fatalf("platform Cypher must use EXISTS subqueries: %s", cypher)
	}
	if grant, exists := strings.Index(cypher, "$allowed_repository_ids"), strings.Index(cypher, "EXISTS {"); grant < 0 || grant > exists {
		t.Fatalf("caller grant must bind before EXISTS in platform Cypher: %s", cypher)
	}
	if !strings.Contains(cypher, "ORDER BY") || !strings.Contains(cypher, "LIMIT $limit") {
		t.Fatalf("platform Cypher must order and limit the anchored read: %s", cypher)
	}
	for _, label := range []string{"CrossplaneXRD", "TerraformResource", "HelmChart", "ArgoCDApplication"} {
		if !strings.Contains(cypher, label) {
			t.Fatalf("platform Cypher lost %s signal: %s", label, cypher)
		}
	}
	for _, label := range []string{"K8sResource", "KustomizeOverlay", "HelmValues"} {
		if strings.Contains(cypher, label) {
			t.Fatalf("platform Cypher must not classify consumer overlay label %s: %s", label, cypher)
		}
	}
}

// TestGetEcosystemDependencyGraphTruthDescribesDependencyGraph proves the
// route reports its own dependency-graph truth, degraded to partial with a
// paging reason on an ordinary has_more page (205 repositories past the
// default limit, no edge or scan bound crossed).
func TestGetEcosystemDependencyGraphTruthDescribesDependencyGraph(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraphEnveloped(t, handler, "/api/v0/ecosystem/dependency-graph?include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	truth := decodeEcosystemDependencyGraphTruth(t, rec)
	reason, _ := truth["reason"].(string)
	if strings.Contains(reason, "per-label ecosystem summary counters") {
		t.Fatalf("truth reason reuses the overview wording: %q", reason)
	}
	if !strings.Contains(reason, "dependency") {
		t.Fatalf("truth reason = %q, want dependency-graph wording", reason)
	}
	if truth["level"] == "partial" {
		t.Fatalf("untruncated truth level = partial, want a complete level: %v", truth)
	}

	many := &ecosystemDependencyGraphFakeReader{}
	for i := 0; i < ecosystemDependencyGraphDefaultLimit+5; i++ {
		name := fmt.Sprintf("repo-%04d", i)
		many.repos = append(many.repos, map[string]any{
			"id": "repository:acme/" + name, "name": name, "repo_slug": "acme/" + name,
		})
	}
	truncHandler := &InfraHandler{Profile: ProfileProduction, Neo4j: many}
	truncRec := serveEcosystemDependencyGraphEnveloped(t, truncHandler, "/api/v0/ecosystem/dependency-graph?include_summaries=false")
	if truncRec.Code != http.StatusOK {
		t.Fatalf("truncated status = %d, want 200; body=%s", truncRec.Code, truncRec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, truncRec)
	if data["truncated"] != true {
		t.Fatalf("data.truncated = %v, want true past the repository cap", data["truncated"])
	}
	truncTruth := decodeEcosystemDependencyGraphTruth(t, truncRec)
	if truncTruth["level"] != "partial" {
		t.Fatalf("truncated truth level = %v, want partial: %v", truncTruth["level"], truncTruth)
	}
	truncReason, _ := truncTruth["reason"].(string)
	if strings.Contains(truncReason, "result truncated at the dependency-graph repository or edge bound") {
		t.Fatalf("ordinary-page truth reason = %q, want a paging note without the bound truncation", truncReason)
	}
	if !strings.Contains(truncReason, "next_cursor") {
		t.Fatalf("ordinary-page truth reason = %q, want a next_cursor paging note", truncReason)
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
		response := assembleEcosystemDependencyGraph(repos, edges, summaries, true, true, ecosystemScopeConnected, false, now)
		if response.TotalRepos != 350 {
			b.Fatalf("TotalRepos = %d, want 350", response.TotalRepos)
		}
	}
}
