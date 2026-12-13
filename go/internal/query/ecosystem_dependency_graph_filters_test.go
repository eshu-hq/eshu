// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ecosystemFilterFakeReader evaluates the filter predicates the handler
// renders into Cypher, but only when the statement text and bound params
// carry them. Dropping a predicate, or forgetting to bind its params on any
// statement (page, count, or match scan), therefore changes the rows or
// fails the call here instead of passing silently.
type ecosystemFilterFakeReader struct {
	repos []map[string]any
	edges []map[string]any
	calls []ecosystemDependencyGraphCall
}

func (f *ecosystemFilterFakeReader) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func (f *ecosystemFilterFakeReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.calls = append(f.calls, ecosystemDependencyGraphCall{cypher: cypher, params: params})
	for _, name := range []string{"org_prefix", "org_slash", "org_colon"} {
		if strings.Contains(cypher, "$"+name) {
			if _, ok := params[name].(string); !ok {
				return nil, fmt.Errorf("param %s referenced by Cypher but not bound", name)
			}
		}
	}
	allowed := ecosystemDependencyGraphAllowedIDs(cypher, params)
	switch {
	case strings.Contains(cypher, "count(r) AS total_count"):
		return ecosystemFakeCountRows(f.filterRepos(cypher, params), cypher, allowed), nil
	case strings.Contains(cypher, "source_id"):
		verb := ""
		if strings.Contains(cypher, "-[rel:SATISFIED_BY]->") {
			verb = "SATISFIED_BY"
		}
		edges := filterEcosystemDependencyGraphEdges(f.edges, verb, allowed, ecosystemDependencyGraphSourceIDs(cypher, params))
		return f.filterEdges(edges, cypher, params), nil
	default:
		return ecosystemFakeRepoRows(f.filterRepos(cypher, params), cypher, params, allowed), nil
	}
}

func (f *ecosystemFilterFakeReader) filterRepos(cypher string, params map[string]any) []map[string]any {
	rows := make([]map[string]any, 0, len(f.repos))
	for _, repo := range f.repos {
		if strings.Contains(cypher, "projector/canonical") {
			indexed := repo["evidence_source"] == "projector/canonical" || repo["has_files"] == true
			if querycontract.StringVal(repo, "name") == "" || !indexed {
				continue
			}
		}
		if strings.Contains(cypher, "$org_prefix") && !ecosystemFakeOrgMatch(repo, params) {
			continue
		}
		rows = append(rows, repo)
	}
	return rows
}

func ecosystemFakeOrgMatch(repo map[string]any, params map[string]any) bool {
	slug := strings.ToLower(querycontract.StringVal(repo, "repo_slug"))
	remote := strings.ToLower(querycontract.StringVal(repo, "remote_url"))
	if strings.HasPrefix(slug, params["org_prefix"].(string)) {
		return true
	}
	return !strings.Contains(slug, "/") &&
		(strings.Contains(remote, params["org_slash"].(string)) || strings.Contains(remote, params["org_colon"].(string)))
}

func (f *ecosystemFilterFakeReader) filterEdges(edges []map[string]any, cypher string, params map[string]any) []map[string]any {
	verbs, _ := params["allowed_verbs"].([]string)
	excluded, _ := params["exclude_tools"].([]string)
	rows := make([]map[string]any, 0, len(edges))
	for _, edge := range edges {
		tool := querycontract.StringVal(edge, "source_tool")
		if tool == "" && querycontract.StringVal(edge, "verb") == "SATISFIED_BY" {
			tool = "crossplane" // coalesce(rel.source_tool, 'crossplane')
		}
		if strings.Contains(cypher, "$allowed_verbs") && !ecosystemFakeContains(verbs, querycontract.StringVal(edge, "verb")) {
			continue
		}
		if strings.Contains(cypher, "$exclude_tools") && ecosystemFakeContains(excluded, tool) {
			continue
		}
		rows = append(rows, edge)
	}
	return rows
}

func ecosystemFakeContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func filterFakeRepo(name, slug, remote, evidence string, hasFiles bool) map[string]any {
	id := "repository:" + slug
	if slug == "" {
		id = "repository:" + name
	}
	return map[string]any{
		"id": id, "name": name, "repo_slug": slug, "remote_url": remote,
		"evidence_source": evidence, "has_files": hasFiles,
	}
}

func filterFakeEdge(src, tgt, verb, tool string) map[string]any {
	return map[string]any{
		"source_id": "repository:" + src, "source_name": path.Base(src), "source_slug": "",
		"target_id": "repository:" + tgt, "target_name": path.Base(tgt), "target_slug": "",
		"verb": verb, "source_tool": tool,
	}
}

const filterCanonical = "projector/canonical"

func ecosystemFilterFixture() *ecosystemFilterFakeReader {
	return &ecosystemFilterFakeReader{
		repos: []map[string]any{
			filterFakeRepo("api", "acme/api", "", filterCanonical, false),
			filterFakeRepo("web", "acme/web", "", "", true), // indexed through REPO_CONTAINS
			filterFakeRepo("ghost", "acme/ghost", "", "", false),
			filterFakeRepo("", "acme/blank", "", filterCanonical, false),
			filterFakeRepo("lab", "acme-labs/lab", "", filterCanonical, false),
			filterFakeRepo("acme", "other/acme", "", filterCanonical, false),
			filterFakeRepo("bare-https", "", "https://github.com/Acme/bare-https.git", filterCanonical, false),
			filterFakeRepo("bare-ssh", "", "git@github.com:acme/bare-ssh.git", filterCanonical, false),
			filterFakeRepo("bare-labs", "", "https://github.com/acme-labs/bare-labs.git", filterCanonical, false),
		},
		edges: []map[string]any{
			filterFakeEdge("acme/api", "acme/web", "USES_MODULE", "terraform"),
			filterFakeEdge("acme/api", "acme/web", "DEPLOYS_FROM", "argocd"),
			filterFakeEdge("acme/api", "acme/web", "DEPLOYS_FROM", "kustomize"),
			filterFakeEdge("acme/api", "acme/web", "READS_CONFIG_FROM", "helm"),
			filterFakeEdge("acme/api", "acme/web", "SATISFIED_BY", ""),
		},
	}
}

func serveFilterGraph(t *testing.T, reader *ecosystemFilterFakeReader, query string) map[string]any {
	t.Helper()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?"+query)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d, want 200; body=%s", query, rec.Code, rec.Body.String())
	}
	return decodeEcosystemDependencyGraph(t, rec)
}

func filterRepoNames(data map[string]any) []string {
	repos, _ := data["repositories"].([]any)
	names := make([]string, 0, len(repos))
	for _, raw := range repos {
		names = append(names, raw.(map[string]any)["name"].(string))
	}
	return names
}

func filterEdgeKeys(t *testing.T, data map[string]any, repo string) []string {
	t.Helper()
	repos, _ := data["repositories"].([]any)
	for _, raw := range repos {
		entry := raw.(map[string]any)
		if entry["name"] != repo {
			continue
		}
		var keys []string
		edges, _ := entry["edges"].([]any)
		for _, edge := range edges {
			e := edge.(map[string]any)
			keys = append(keys, e["verb"].(string)+":"+e["source_tool"].(string))
		}
		sort.Strings(keys)
		return keys
	}
	t.Fatalf("repository %q not in response", repo)
	return nil
}

func assertFilterNames(t *testing.T, query string, data map[string]any, want []string, wantTotal int) {
	t.Helper()
	if got := filterRepoNames(data); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: repositories = %q, want %q", query, got, want)
	}
	if got := data["total_count"]; got != float64(wantTotal) {
		t.Fatalf("%s: total_count = %v, want %d", query, got, wantTotal)
	}
}

func TestEcosystemGraphExcludesStubsAndEmptyNamesByDefault(t *testing.T) {
	t.Parallel()
	query := "scope=all&org=acme"
	data := serveFilterGraph(t, ecosystemFilterFixture(), query)
	assertFilterNames(t, query, data, []string{"api", "bare-https", "bare-ssh", "web"}, 4)

	reader := ecosystemFilterFixture()
	data = serveFilterGraph(t, reader, "scope=all&include_stubs=true")
	assertFilterNames(t, "include_stubs=true", data,
		[]string{"", "acme", "api", "bare-https", "bare-labs", "bare-ssh", "ghost", "lab", "web"}, 9)
	for _, call := range reader.calls {
		if strings.Contains(call.cypher, filterCanonical) {
			t.Fatalf("include_stubs=true still carries the stub predicate: %s", call.cypher)
		}
	}
	data = serveFilterGraph(t, ecosystemFilterFixture(), "scope=all")
	assertFilterNames(t, "default", data, []string{"acme", "api", "bare-https", "bare-labs", "bare-ssh", "lab", "web"}, 7)
}

func TestEcosystemGraphOrgMatchesSlugOrRemoteWithoutCollisions(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"scope=all&org=acme", "scope=all&org=ACME", "scope=all&org=%20Acme%20"} {
		data := serveFilterGraph(t, ecosystemFilterFixture(), query)
		// acme-labs (slug and remote) and other/acme (repo-name collision) stay out.
		assertFilterNames(t, query, data, []string{"api", "bare-https", "bare-ssh", "web"}, 4)
	}
	data := serveFilterGraph(t, ecosystemFilterFixture(), "scope=all&org=acme-labs")
	assertFilterNames(t, "org=acme-labs", data, []string{"bare-labs", "lab"}, 2)
	data = serveFilterGraph(t, ecosystemFilterFixture(), "scope=all&org=nobody")
	assertFilterNames(t, "org=nobody", data, []string{}, 0)
	// The derived org is empty for slugless remote-matched rows, so the
	// echo must follow the requested org instead.
	data = serveFilterGraph(t, ecosystemFilterFixture(), "scope=all&org=acme")
	if data["org"] != "acme" {
		t.Fatalf("org = %v, want acme", data["org"])
	}
}

func TestEcosystemGraphOrgAndStubFiltersApplyToMatchScan(t *testing.T) {
	t.Parallel()
	query := "scope=all&org=acme&match=*b*"
	data := serveFilterGraph(t, ecosystemFilterFixture(), query)
	assertFilterNames(t, query, data, []string{"bare-https", "bare-ssh", "web"}, 3)
}

func TestEcosystemGraphOrgKeepsGrantIsolation(t *testing.T) {
	t.Parallel()
	reader := ecosystemFilterFixture()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	granted := []string{"repository:acme/api", "repository:other/acme", "repository:acme-labs/lab"}
	rec := serveEcosystemDependencyGraphScoped(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&org=acme",
		AuthContext{Mode: AuthModeScoped, TenantID: "tenant-acme", AllowedRepositoryIDs: granted})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	assertFilterNames(t, "scoped org", decodeEcosystemDependencyGraph(t, rec), []string{"api"}, 1)
	for _, call := range reader.calls {
		if strings.Contains(call.cypher, "source_id") {
			continue
		}
		grant := strings.Index(call.cypher, "r.id IN $allowed_repository_ids")
		org := strings.Index(call.cypher, "STARTS WITH $org_prefix")
		stub := strings.Index(call.cypher, filterCanonical)
		order := strings.Index(call.cypher, "ORDER BY")
		if order < 0 {
			order = len(call.cypher)
		}
		if grant < 0 || org < grant || stub < grant || org > order || stub > order {
			t.Fatalf("grant must precede org and stub predicates, all before ORDER BY: %s", call.cypher)
		}
		if !strings.Contains(call.cypher, "AND (toLower(coalesce(r.repo_slug, '')) STARTS WITH $org_prefix OR (NOT (") {
			t.Fatalf("org disjunction must be parenthesized so it cannot bypass the grant: %s", call.cypher)
		}
	}
}

func TestEcosystemGraphVerbsFilterNarrowsEdgesAndSkipsStatements(t *testing.T) {
	t.Parallel()
	cases := []struct {
		query      string
		wantEdges  []string
		wantDirect int
		wantSat    int
		wantVerbs  []string
	}{
		{"verbs=DEPENDS_ON,USES_MODULE", []string{"USES_MODULE:terraform"}, 1, 0, []string{"DEPENDS_ON", "USES_MODULE"}},
		{"verbs=uses_module,%20USES_MODULE%20,deploys_from", []string{"DEPLOYS_FROM:argocd", "DEPLOYS_FROM:kustomize", "USES_MODULE:terraform"}, 1, 0, []string{"DEPLOYS_FROM", "USES_MODULE"}},
		{"verbs=SATISFIED_BY", []string{"SATISFIED_BY:crossplane"}, 0, 1, nil},
		{"verbs=SATISFIED_BY,READS_CONFIG_FROM", []string{"READS_CONFIG_FROM:helm", "SATISFIED_BY:crossplane"}, 1, 1, []string{"READS_CONFIG_FROM"}},
		{"", []string{"DEPLOYS_FROM:argocd", "DEPLOYS_FROM:kustomize", "READS_CONFIG_FROM:helm", "SATISFIED_BY:crossplane", "USES_MODULE:terraform"}, 1, 1, nil},
	}
	for _, tc := range cases {
		reader := ecosystemFilterFixture()
		data := serveFilterGraph(t, reader, "scope=all&"+tc.query)
		if got := filterEdgeKeys(t, data, "api"); !reflect.DeepEqual(got, tc.wantEdges) {
			t.Fatalf("%q: edges = %q, want %q", tc.query, got, tc.wantEdges)
		}
		direct, sat := 0, 0
		for _, call := range reader.calls {
			switch {
			case strings.Contains(call.cypher, "-[rel:SATISFIED_BY]->"):
				sat++
			case strings.Contains(call.cypher, "source_id"):
				direct++
				if tc.wantVerbs != nil && !reflect.DeepEqual(call.params["allowed_verbs"], tc.wantVerbs) {
					t.Fatalf("%q: allowed_verbs = %v, want %v", tc.query, call.params["allowed_verbs"], tc.wantVerbs)
				}
			}
		}
		if direct != tc.wantDirect || sat != tc.wantSat {
			t.Fatalf("%q: direct=%d satisfied=%d edge statements, want %d and %d", tc.query, direct, sat, tc.wantDirect, tc.wantSat)
		}
	}
}

func TestEcosystemGraphExcludeToolsFilterDropsEdgesInCypherAndAssembly(t *testing.T) {
	t.Parallel()
	reader := ecosystemFilterFixture()
	data := serveFilterGraph(t, reader, "scope=all&exclude_tools=Kustomize,helm,kustomize")
	want := []string{"DEPLOYS_FROM:argocd", "SATISFIED_BY:crossplane", "USES_MODULE:terraform"}
	if got := filterEdgeKeys(t, data, "api"); !reflect.DeepEqual(got, want) {
		t.Fatalf("edges = %q, want %q", got, want)
	}
	for _, call := range reader.calls {
		if strings.Contains(call.cypher, "source_id") && !reflect.DeepEqual(call.params["exclude_tools"], []string{"helm", "kustomize"}) {
			t.Fatalf("exclude_tools = %v, want sorted deduplicated [helm kustomize]: %s", call.params["exclude_tools"], call.cypher)
		}
	}
	// An unstamped SATISFIED_BY edge reports crossplane, so excluding it must drop it.
	data = serveFilterGraph(t, ecosystemFilterFixture(), "scope=all&exclude_tools=crossplane")
	for _, key := range filterEdgeKeys(t, data, "api") {
		if strings.HasPrefix(key, "SATISFIED_BY") {
			t.Fatalf("exclude_tools=crossplane kept %s", key)
		}
	}
}

// TestFilterEcosystemEdgesAssemblyIsIndependentOfCypher proves the Go-side
// filter holds even when the backend returns rows the Cypher should have cut.
func TestFilterEcosystemEdgesAssemblyIsIndependentOfCypher(t *testing.T) {
	t.Parallel()
	edges := []ecosystemEdgeRow{
		{SourceID: "a", TargetID: "b", Verb: "USES_MODULE", SourceTool: "terraform"},
		{SourceID: "a", TargetID: "b", Verb: "DEPLOYS_FROM", SourceTool: "helm"},
		{SourceID: "a", TargetID: "b", Verb: "SATISFIED_BY"},
	}
	got := filterEcosystemEdges(edges, ecosystemEdgeFilter{verbs: []string{"SATISFIED_BY", "USES_MODULE"}, excludeTools: []string{"crossplane"}})
	if len(got) != 1 || got[0].Verb != "USES_MODULE" {
		t.Fatalf("filtered edges = %+v, want only USES_MODULE", got)
	}
	if all := filterEcosystemEdges(edges, ecosystemEdgeFilter{}); len(all) != len(edges) {
		t.Fatalf("empty filter dropped edges: %+v", all)
	}
}

func TestEcosystemGraphPaginationStaysCoherentUnderAllFilters(t *testing.T) {
	t.Parallel()
	reader := &ecosystemFilterFakeReader{}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("svc-%d", i)
		reader.repos = append(reader.repos,
			filterFakeRepo(name, "acme/"+name, "", filterCanonical, false),
			filterFakeRepo(fmt.Sprintf("ghost-%d", i), "acme/ghost-"+name, "", "", false),
			filterFakeRepo(fmt.Sprintf("noise-%d", i), "noise/"+name, "", filterCanonical, false))
		next := fmt.Sprintf("svc-%d", (i+1)%6)
		reader.edges = append(reader.edges,
			filterFakeEdge(name, next, "USES_MODULE", "terraform"),
			filterFakeEdge(name, next, "DEPLOYS_FROM", "helm"),
			filterFakeEdge(name, next, "READS_CONFIG_FROM", "terraform"))
	}
	for i := range reader.repos {
		reader.repos[i]["id"] = "repository:" + querycontract.StringVal(reader.repos[i], "name")
	}
	base := "/api/v0/ecosystem/dependency-graph?scope=all&org=acme&limit=2&verbs=USES_MODULE,DEPLOYS_FROM&exclude_tools=helm"
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	names, pages := walkEcosystemPages(t, handler, base)
	if want := []string{"svc-0", "svc-1", "svc-2", "svc-3", "svc-4", "svc-5"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("walk names = %q, want %q", names, want)
	}
	if len(pages) != 3 {
		t.Fatalf("pages = %d, want 3", len(pages))
	}
	for i, page := range pages {
		if page["total_count"] != float64(6) {
			t.Fatalf("page %d total_count = %v, want 6", i, page["total_count"])
		}
		if page["has_more"] != (i < 2) {
			t.Fatalf("page %d has_more = %v", i, page["has_more"])
		}
		for _, raw := range page["repositories"].([]any) {
			entry := raw.(map[string]any)
			edges := entry["edges"].([]any)
			if len(edges) != 1 || edges[0].(map[string]any)["verb"] != "USES_MODULE" {
				t.Fatalf("page %d %v edges = %v, want one USES_MODULE edge", i, entry["name"], edges)
			}
		}
	}
	names, pages = walkEcosystemPages(t, handler, base+"&include_stubs=true")
	if len(names) != 12 || pages[0]["total_count"] != float64(12) {
		t.Fatalf("include_stubs walk = %d repos, total_count %v; want 12 each", len(names), pages[0]["total_count"])
	}
}

func TestEcosystemGraphRejectsInvalidFilterParams(t *testing.T) {
	t.Parallel()
	for _, query := range []string{
		"include_stubs=bogus", "include_stubs=TRUE",
		"org=acme/", "org=acme//x", "org=a:b", "org=" + url.QueryEscape(`a\b`), "org=%20%20", "org=" + strings.Repeat("a", 201),
		"verbs=NOPE", "verbs=DEPENDS_ON,", "verbs=,", "verbs=DEPENDS_ON,NOPE", "verbs=%20",
		"exclude_tools=nope", "exclude_tools=helm,", "exclude_tools=,", "exclude_tools=helm,nope",
	} {
		reader := ecosystemFilterFixture()
		handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
		rec := serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?"+query)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body=%s", query, rec.Code, rec.Body.String())
		}
		if len(reader.calls) != 0 {
			t.Fatalf("%s: graph calls = %d, want 0", query, len(reader.calls))
		}
	}
	// 200 characters is the documented ceiling and must still pass.
	serveFilterGraph(t, ecosystemFilterFixture(), "scope=all&org="+strings.Repeat("a", 200))
}
