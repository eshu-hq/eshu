// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ecosystemDependencyGraphFakeReader simulates a repo-anchored graph where
// the grant predicate is the only thing separating tenants: when a query
// carries $allowed_repository_ids it returns only rows whose repositories
// are inside the bound grant, and when the predicate is absent it returns
// the full cross-tenant dataset. Deleting the grant predicate from the
// handler therefore fails the scoped tests instead of silently passing.
type ecosystemDependencyGraphFakeReader struct {
	calls []ecosystemDependencyGraphCall
	repos []map[string]any
	edges []map[string]any
	// evaluatePlatform, when set, makes the fake evaluate platform-scope
	// EXISTS signals from the emitted Cypher against edges and labels
	// instead of returning every repository. labels maps a repository id
	// to the platform-definition entity labels it contains.
	evaluatePlatform bool
	labels           map[string][]string
}

type ecosystemDependencyGraphCall struct {
	cypher string
	params map[string]any
}

func (f *ecosystemDependencyGraphFakeReader) RunSingle(
	_ context.Context, _ string, _ map[string]any,
) (map[string]any, error) {
	return nil, nil
}

func (f *ecosystemDependencyGraphFakeReader) Run(
	_ context.Context, cypher string, params map[string]any,
) ([]map[string]any, error) {
	f.calls = append(f.calls, ecosystemDependencyGraphCall{cypher: cypher, params: params})
	allowed := ecosystemDependencyGraphAllowedIDs(cypher, params)
	repos := f.repos
	if f.evaluatePlatform && strings.Contains(cypher, "HelmChart") {
		repos = f.platformFilteredRepos(cypher)
	}
	switch {
	case strings.Contains(cypher, "count(r) AS total_count"):
		return ecosystemFakeCountRows(repos, cypher, allowed), nil
	case strings.Contains(cypher, "source_id"):
		// An edge read projects source_id; the repository reads never do,
		// even when their EXISTS subqueries mention SATISFIED_BY.
		verb := ""
		if strings.Contains(cypher, "SATISFIED_BY") {
			verb = "SATISFIED_BY"
		}
		return filterEcosystemDependencyGraphEdges(f.edges, verb, allowed, ecosystemDependencyGraphSourceIDs(cypher, params)), nil
	default:
		return ecosystemFakeRepoRows(repos, cypher, params, allowed), nil
	}
}

func ecosystemDependencyGraphAllowedIDs(cypher string, params map[string]any) map[string]bool {
	if !strings.Contains(cypher, "$allowed_repository_ids") {
		return nil
	}
	allowed := map[string]bool{}
	for _, key := range []string{"allowed_repository_ids", "allowed_scope_ids"} {
		ids, _ := params[key].([]string)
		for _, id := range ids {
			allowed[id] = true
		}
	}
	return allowed
}

// ecosystemDependencyGraphSourceIDs returns the anchored source set when
// the edge statement binds $repo_ids, or nil when it does not. Dropping the
// anchor from the handler therefore fails the anchored-edge assertions.
func ecosystemDependencyGraphSourceIDs(cypher string, params map[string]any) map[string]bool {
	if !strings.Contains(cypher, "$repo_ids") {
		return nil
	}
	sources := map[string]bool{}
	ids, _ := params["repo_ids"].([]string)
	for _, id := range ids {
		sources[id] = true
	}
	return sources
}

func filterEcosystemDependencyGraphEdges(
	edges []map[string]any, verb string, allowed map[string]bool, sources map[string]bool,
) []map[string]any {
	rows := make([]map[string]any, 0, len(edges))
	for _, edge := range edges {
		if verb == "SATISFIED_BY" && querycontract.StringVal(edge, "verb") != "SATISFIED_BY" {
			continue
		}
		if verb == "" && querycontract.StringVal(edge, "verb") == "SATISFIED_BY" {
			continue
		}
		if allowed != nil &&
			(!allowed[querycontract.StringVal(edge, "source_id")] ||
				!allowed[querycontract.StringVal(edge, "target_id")]) {
			continue
		}
		if sources != nil && !sources[querycontract.StringVal(edge, "source_id")] {
			continue
		}
		rows = append(rows, edge)
	}
	return rows
}

func ecosystemDependencyGraphFixture() *ecosystemDependencyGraphFakeReader {
	return &ecosystemDependencyGraphFakeReader{
		repos: []map[string]any{
			{"id": "repository:acme/terraform-modules-aws", "name": "terraform-modules-aws", "repo_slug": "acme/terraform-modules-aws"},
			{"id": "repository:acme/terraform-stack-app", "name": "terraform-stack-app", "repo_slug": "acme/terraform-stack-app"},
			{"id": "repository:other/secret-app", "name": "secret-app", "repo_slug": "other/secret-app"},
		},
		edges: []map[string]any{
			{
				"source_id": "repository:acme/terraform-stack-app", "source_name": "terraform-stack-app", "source_slug": "acme/terraform-stack-app",
				"target_id": "repository:acme/terraform-modules-aws", "target_name": "terraform-modules-aws", "target_slug": "acme/terraform-modules-aws",
				"verb": "USES_MODULE", "source_tool": "terraform",
			},
			{
				"source_id": "repository:acme/terraform-stack-app", "source_name": "terraform-stack-app", "source_slug": "acme/terraform-stack-app",
				"target_id": "repository:other/secret-app", "target_name": "secret-app", "target_slug": "other/secret-app",
				"verb": "DEPLOYS_FROM", "source_tool": "argocd",
			},
		},
	}
}

func serveEcosystemDependencyGraph(t *testing.T, handler *InfraHandler, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func decodeEcosystemDependencyGraph(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if envelope.Data == nil {
		var plain map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &plain); err != nil {
			t.Fatalf("decode plain response: %v; body=%s", err, rec.Body.String())
		}
		return plain
	}
	return envelope.Data
}

// TestGetEcosystemDependencyGraphReturnsConnectedRepositoriesWithEdges proves
// the default connected scope returns deterministic repositories with sorted
// outgoing dependencies and typed edges in one call.
func TestGetEcosystemDependencyGraphReturnsConnectedRepositoriesWithEdges(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}

	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	if got := data["scope"]; got != "connected" {
		t.Fatalf("scope = %v, want connected", got)
	}
	if got := data["org"]; got != "" {
		t.Fatalf("org = %v, want empty for a multi-org result", got)
	}
	repos, _ := data["repositories"].([]any)
	if len(repos) != 3 {
		t.Fatalf("repositories = %d, want 3; data=%v", len(repos), data)
	}
	first, _ := repos[0].(map[string]any)
	if got := first["name"]; got != "secret-app" {
		t.Fatalf("first repository = %v, want secret-app in name order", got)
	}
	var stack map[string]any
	for _, raw := range repos {
		repo, _ := raw.(map[string]any)
		if repo["name"] == "terraform-stack-app" {
			stack = repo
		}
		if _, present := repo["file_count"]; present {
			t.Fatalf("file_count present with include_summaries=false: %v", repo)
		}
	}
	if stack == nil {
		t.Fatal("terraform-stack-app missing from repositories")
	}
	deps, _ := stack["dependencies"].([]any)
	if len(deps) != 2 || deps[0] != "secret-app" || deps[1] != "terraform-modules-aws" || stack["id"] != "repository:acme/terraform-stack-app" {
		t.Fatalf("dependencies/id = %v/%v, want sorted deps and canonical id", deps, stack["id"])
	}
	edges, _ := stack["edges"].([]any)
	if len(edges) != 2 || edges[0].(map[string]any)["target_id"] != "repository:other/secret-app" || edges[1].(map[string]any)["target_id"] != "repository:acme/terraform-modules-aws" {
		t.Fatalf("edges = %v, want 2 typed edges with canonical target_id values", edges)
	}
}

// TestGetEcosystemDependencyGraphRejectsInvalidParameters proves bad scope,
// glob, and boolean inputs fail closed with 400 before any graph read.
func TestGetEcosystemDependencyGraphRejectsInvalidParameters(t *testing.T) {
	t.Parallel()
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf("repo-%d-*", i)
	}
	cases := []string{
		"/api/v0/ecosystem/dependency-graph?scope=bogus",
		"/api/v0/ecosystem/dependency-graph?match=[bad",
		"/api/v0/ecosystem/dependency-graph?match=" + strings.Join(many, ","),
		"/api/v0/ecosystem/dependency-graph?include_summaries=banana",
		"/api/v0/ecosystem/dependency-graph?match=api-*,",
	}
	for _, target := range cases {
		reader := ecosystemDependencyGraphFixture()
		handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
		rec := serveEcosystemDependencyGraph(t, handler, target)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body=%s", target, rec.Code, rec.Body.String())
		}
		if len(reader.calls) != 0 {
			t.Fatalf("%s: graph calls = %d, want 0 for invalid input", target, len(reader.calls))
		}
	}
}

// ecosystemSummaryFakeStore records the batch summary calls so a test can
// prove the handler reads summaries once for the whole set, never per
// repository.
type ecosystemSummaryFakeStore struct {
	calls     int
	requested [][]string
	coverages map[string]RepositoryContentCoverage
}

func (s *ecosystemSummaryFakeStore) RepositoriesCoverage(
	_ context.Context, repoIDs []string,
) (map[string]RepositoryContentCoverage, error) {
	s.calls++
	s.requested = append(s.requested, append([]string(nil), repoIDs...))
	out := make(map[string]RepositoryContentCoverage, len(repoIDs))
	for _, id := range repoIDs {
		if coverage, ok := s.coverages[id]; ok {
			out[id] = coverage
		}
	}
	return out, nil
}

func serveEcosystemDependencyGraphScoped(
	t *testing.T, handler *InfraHandler, target string, auth AuthContext,
) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), auth))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestGetEcosystemDependencyGraphScopedGrantBindsBothEndpoints is the
// mutation-resistant isolation proof: the fake backend only filters when the
// Cypher carries $allowed_repository_ids, so deleting the grant predicate
// from any statement leaks the other tenant's repository and edge here.
func TestGetEcosystemDependencyGraphScopedGrantBindsBothEndpoints(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	summaries := &ecosystemSummaryFakeStore{coverages: map[string]RepositoryContentCoverage{}}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader, EcosystemSummaries: summaries}
	granted := []string{
		"repository:acme/terraform-modules-aws",
		"repository:acme/terraform-stack-app",
	}
	rec := serveEcosystemDependencyGraphScoped(t, handler,
		"/api/v0/ecosystem/dependency-graph",
		AuthContext{Mode: AuthModeScoped, TenantID: "tenant-acme", AllowedRepositoryIDs: granted})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(reader.calls) != 4 {
		t.Fatalf("graph calls = %d, want 4 (repositories, count, direct edges, SATISFIED_BY)", len(reader.calls))
	}
	for _, call := range reader.calls {
		if !strings.Contains(call.cypher, "$allowed_repository_ids") {
			t.Fatalf("scoped Cypher missing $allowed_repository_ids before filtering: %s", call.cypher)
		}
		if strings.Contains(call.cypher, "count(r) AS total_count") {
			continue // The single-row aggregate is bounded without LIMIT.
		}
		if !strings.Contains(call.cypher, "LIMIT") {
			t.Fatalf("scoped Cypher missing bounded LIMIT: %s", call.cypher)
		}
	}
	// The two edge statements must bind the grant on both endpoints.
	for _, call := range reader.calls {
		if !strings.Contains(call.cypher, "source_id") {
			continue
		}
		if got := strings.Count(call.cypher, "$allowed_repository_ids"); got < 2 {
			t.Fatalf("edge Cypher binds $allowed_repository_ids %d times, want both endpoints: %s", got, call.cypher)
		}
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	if len(repos) != 2 {
		t.Fatalf("repositories = %d, want the 2 granted repositories; data=%v", len(repos), data)
	}
	if got := data["org"]; got != "acme" {
		t.Fatalf("org = %v, want acme for a single-owner result", got)
	}
	for _, raw := range repos {
		repo, _ := raw.(map[string]any)
		if repo["name"] == "secret-app" {
			t.Fatalf("cross-tenant repository leaked into scoped graph: %v", data)
		}
		if repo["name"] == "terraform-stack-app" {
			deps, _ := repo["dependencies"].([]any)
			if len(deps) != 1 || deps[0] != "terraform-modules-aws" {
				t.Fatalf("dependencies = %v, want only the granted target", deps)
			}
		}
	}
	if summaries.calls != 1 {
		t.Fatalf("summary calls = %d, want exactly 1 batch call", summaries.calls)
	}
	for _, id := range summaries.requested[0] {
		if id == "repository:other/secret-app" {
			t.Fatalf("summary read requested a cross-tenant repository: %v", summaries.requested[0])
		}
	}
}

// TestGetEcosystemDependencyGraphEmptyGrantReturnsEmptyWithoutBackendReads
// proves an empty grant is a real 200 empty graph with zero graph and zero
// Postgres reads.
func TestGetEcosystemDependencyGraphEmptyGrantReturnsEmptyWithoutBackendReads(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	summaries := &ecosystemSummaryFakeStore{coverages: map[string]RepositoryContentCoverage{}}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader, EcosystemSummaries: summaries}
	rec := serveEcosystemDependencyGraphScoped(t, handler,
		"/api/v0/ecosystem/dependency-graph",
		AuthContext{Mode: AuthModeScoped, TenantID: "tenant-none"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(reader.calls) != 0 {
		t.Fatalf("graph calls = %d, want 0 for an empty grant", len(reader.calls))
	}
	if summaries.calls != 0 {
		t.Fatalf("summary calls = %d, want 0 for an empty grant", summaries.calls)
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	if got := data["total_repos"]; got != float64(0) {
		t.Fatalf("total_repos = %v, want 0", got)
	}
	repos, _ := data["repositories"].([]any)
	if len(repos) != 0 {
		t.Fatalf("repositories = %v, want empty", repos)
	}
	if !strings.Contains(rec.Body.String(), `"repositories":[]`) {
		t.Fatalf("repositories must serialize as an empty array, body=%s", rec.Body.String())
	}
}

// TestGetEcosystemDependencyGraphIncludesSummariesInOneBatchCall proves the
// default summary fields come from exactly one batch call, with sorted
// languages and entity types ranked by count then name, capped at ten.
func TestGetEcosystemDependencyGraphIncludesSummariesInOneBatchCall(t *testing.T) {
	t.Parallel()
	reader := ecosystemDependencyGraphFixture()
	entityTypes := make([]RepositoryEntityTypeCount, 0, 12)
	entityTypes = append(entityTypes, RepositoryEntityTypeCount{EntityType: "TerraformResource", Count: 500})
	for i := 0; i < 11; i++ {
		entityTypes = append(entityTypes, RepositoryEntityTypeCount{
			EntityType: fmt.Sprintf("Kind%02d", i), Count: 10,
		})
	}
	summaries := &ecosystemSummaryFakeStore{coverages: map[string]RepositoryContentCoverage{
		"repository:acme/terraform-stack-app": {
			Available:   true,
			FileCount:   57,
			EntityCount: 737,
			Languages: []RepositoryLanguageCount{
				{Language: "yaml", FileCount: 20},
				{Language: "hcl", FileCount: 37},
			},
			EntityTypes: entityTypes,
		},
	}}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader, EcosystemSummaries: summaries}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?scope=all")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if summaries.calls != 1 {
		t.Fatalf("summary calls = %d, want exactly 1 batch call for the whole set", summaries.calls)
	}
	if got := len(summaries.requested[0]); got != 3 {
		t.Fatalf("batch requested %d repositories, want all 3 in one call", got)
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	var stack map[string]any
	for _, raw := range repos {
		repo, _ := raw.(map[string]any)
		if repo["name"] == "terraform-stack-app" {
			stack = repo
		}
	}
	if stack == nil {
		t.Fatal("terraform-stack-app missing")
	}
	if got := stack["file_count"]; got != float64(57) {
		t.Fatalf("file_count = %v, want 57", got)
	}
	if got := stack["entity_count"]; got != float64(737) {
		t.Fatalf("entity_count = %v, want 737", got)
	}
	languages, _ := stack["languages"].([]any)
	if len(languages) != 2 || languages[0] != "hcl" || languages[1] != "yaml" {
		t.Fatalf("languages = %v, want sorted [hcl yaml]", languages)
	}
	types, _ := stack["entity_types"].([]any)
	if len(types) != 10 {
		t.Fatalf("entity_types = %d entries, want the top 10", len(types))
	}
	if types[0] != "TerraformResource" || types[1] != "Kind00" {
		t.Fatalf("entity_types order = %v, want count-desc then name-asc", types)
	}
}

// TestGetEcosystemDependencyGraphMatchFiltersByNameAndSlug proves the glob
// list matches repository names and full slugs.
func TestGetEcosystemDependencyGraphMatchFiltersByNameAndSlug(t *testing.T) {
	t.Parallel()
	for _, target := range []string{
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&match=terraform-*",
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&match=acme/terraform-*",
	} {
		reader := ecosystemDependencyGraphFixture()
		handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
		rec := serveEcosystemDependencyGraph(t, handler, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
		}
		data := decodeEcosystemDependencyGraph(t, rec)
		repos, _ := data["repositories"].([]any)
		if len(repos) != 2 {
			t.Fatalf("%s: repositories = %d, want the 2 terraform repositories", target, len(repos))
		}
		if got := data["org"]; got != "acme" {
			t.Fatalf("%s: org = %v, want acme", target, got)
		}
	}
}

// TestGetEcosystemDependencyGraphNilBackendReturns503WithoutRetryAfter pins the
// OpenAPI config-state contract: a nil graph backend answers 503 with no
// Retry-After header, matching sibling getGraphSummaryPacket.
func TestGetEcosystemDependencyGraphNilBackendReturns503WithoutRetryAfter(t *testing.T) {
	t.Parallel()
	handler := &InfraHandler{Profile: ProfileProduction}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if retryAfter := rec.Header().Get("Retry-After"); retryAfter != "" {
		t.Fatalf("Retry-After = %q, want empty for unconfigured backend", retryAfter)
	}
}
