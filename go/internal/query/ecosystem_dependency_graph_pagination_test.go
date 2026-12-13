// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ecosystemFakeGrantFiltered returns the fake repositories visible under the
// bound grant, mirroring the handler contract that the grant predicate must
// be present in the Cypher text before any filtering happens.
func ecosystemFakeGrantFiltered(
	repos []map[string]any, cypher string, allowed map[string]bool,
) []map[string]any {
	repoAllowed := allowed
	if !strings.Contains(cypher, "r.id IN $allowed_repository_ids") {
		repoAllowed = nil
	}
	rows := make([]map[string]any, 0, len(repos))
	for _, repo := range repos {
		if repoAllowed != nil && !repoAllowed[querycontract.StringVal(repo, "id")] {
			continue
		}
		rows = append(rows, repo)
	}
	return rows
}

// ecosystemFakeCountRows answers the count(r) statement with the grant-bound
// repository total, so dropping the grant from the count Cypher leaks the
// ungranted total into total_count and fails the scoped pagination tests.
func ecosystemFakeCountRows(repos []map[string]any, cypher string, allowed map[string]bool) []map[string]any {
	return []map[string]any{{"total_count": len(ecosystemFakeGrantFiltered(repos, cypher, allowed))}}
}

// ecosystemFakeRepoRows answers a repository statement the way the graph
// would: grant first, then ORDER BY name, id, then the keyset cursor
// predicate (only when the statement binds $cursor_name/$cursor_id), then
// LIMIT. Dropping the cursor predicate from the handler therefore repeats
// page one forever and fails the walk tests.
func ecosystemFakeRepoRows(
	repos []map[string]any, cypher string, params map[string]any, allowed map[string]bool,
) []map[string]any {
	rows := ecosystemFakeGrantFiltered(repos, cypher, allowed)
	sort.Slice(rows, func(i, j int) bool {
		left, right := querycontract.StringVal(rows[i], "name"), querycontract.StringVal(rows[j], "name")
		if left != right {
			return left < right
		}
		return querycontract.StringVal(rows[i], "id") < querycontract.StringVal(rows[j], "id")
	})
	if strings.Contains(cypher, "$cursor_name") {
		cursorName, _ := params["cursor_name"].(string)
		cursorID, _ := params["cursor_id"].(string)
		filtered := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			name := querycontract.StringVal(row, "name")
			if name > cursorName || (name == cursorName && querycontract.StringVal(row, "id") > cursorID) {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if limit, ok := params["limit"].(int); ok && limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// ecosystemPaginationFixture builds a fake reader with n repositories named
// repo-0000.. in deterministic name order, each depending on the next one.
func ecosystemPaginationFixture(n int) *ecosystemDependencyGraphFakeReader {
	reader := &ecosystemDependencyGraphFakeReader{}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("repo-%04d", i)
		reader.repos = append(reader.repos, map[string]any{
			"id": "repository:acme/" + name, "name": name, "repo_slug": "acme/" + name,
		})
		if i+1 < n {
			next := fmt.Sprintf("repo-%04d", i+1)
			reader.edges = append(reader.edges, map[string]any{
				"source_id": "repository:acme/" + name, "source_name": name, "source_slug": "acme/" + name,
				"target_id": "repository:acme/" + next, "target_name": next, "target_slug": "acme/" + next,
				"verb": "USES_MODULE", "source_tool": "terraform",
			})
		}
	}
	return reader
}

// walkEcosystemPages follows next_cursor until has_more is false and returns
// the concatenated repository names plus every page payload.
func walkEcosystemPages(t *testing.T, handler *InfraHandler, base string) ([]string, []map[string]any) {
	t.Helper()
	var names []string
	var pages []map[string]any
	cursor := ""
	for page := 0; page < 20; page++ {
		target := base
		if cursor != "" {
			sep := "&"
			if !strings.Contains(target, "?") {
				sep = "?"
			}
			target += sep + "cursor=" + url.QueryEscape(cursor)
		}
		rec := serveEcosystemDependencyGraph(t, handler, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
		}
		data := decodeEcosystemDependencyGraph(t, rec)
		pages = append(pages, data)
		repos, _ := data["repositories"].([]any)
		if got := data["total_repos"]; got != float64(len(repos)) {
			t.Fatalf("%s: total_repos = %v, want len(repositories)=%d", target, got, len(repos))
		}
		for _, raw := range repos {
			repo, _ := raw.(map[string]any)
			names = append(names, repo["name"].(string))
		}
		hasMore, _ := data["has_more"].(bool)
		if got := data["truncated"]; got != hasMore {
			t.Fatalf("%s: truncated = %v, want has_more=%v", target, got, hasMore)
		}
		next, _ := data["next_cursor"].(string)
		if !hasMore {
			if next != "" {
				t.Fatalf("%s: next_cursor = %q on the last page, want omitted", target, next)
			}
			return names, pages
		}
		if next == "" {
			t.Fatalf("%s: has_more=true without next_cursor", target)
		}
		cursor = next
	}
	t.Fatal("pagination walk did not terminate in 20 pages")
	return nil, nil
}

// TestGetEcosystemDependencyGraphPaginationWalksAllScopes proves keyset
// pagination covers every scope exactly once, in name order, with a stable
// total_count on every page.
func TestGetEcosystemDependencyGraphPaginationWalksAllScopes(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"connected", "platform", "all"} {
		reader := ecosystemPaginationFixture(7)
		handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
		names, pages := walkEcosystemPages(t, handler,
			"/api/v0/ecosystem/dependency-graph?scope="+scope+"&include_summaries=false&limit=3")
		if len(pages) != 3 {
			t.Fatalf("scope=%s: pages = %d, want 3", scope, len(pages))
		}
		want := []string{"repo-0000", "repo-0001", "repo-0002", "repo-0003", "repo-0004", "repo-0005", "repo-0006"}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("scope=%s: walked %v, want %v", scope, names, want)
		}
		for _, page := range pages {
			if got := page["total_count"]; got != float64(7) {
				t.Fatalf("scope=%s: total_count = %v, want 7 on every page", scope, got)
			}
		}
	}
}

// TestGetEcosystemDependencyGraphPaginationDefaultLimit proves the default
// page size is 200 and the cursor still advances past 500 repositories.
func TestGetEcosystemDependencyGraphPaginationDefaultLimitAndPastFiveHundred(t *testing.T) {
	t.Parallel()
	reader := ecosystemPaginationFixture(505)
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	names, pages := walkEcosystemPages(t, handler, "/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false")
	if len(names) != 505 || len(pages) != 3 {
		t.Fatalf("walked %d repositories in %d pages, want 505 in 3 pages (200/200/105)", len(names), len(pages))
	}
	if names[0] != "repo-0000" || names[504] != "repo-0504" {
		t.Fatalf("walk bounds = %s..%s, want repo-0000..repo-0504", names[0], names[504])
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Fatalf("duplicate repository across pages: %s", name)
		}
		seen[name] = true
	}
	if got := pages[0]["total_count"]; got != float64(505) {
		t.Fatalf("total_count = %v, want 505", got)
	}
}

// TestGetEcosystemDependencyGraphPaginationWithMatch proves cursor, limit,
// and total_count apply after match filtering, not before it.
func TestGetEcosystemDependencyGraphPaginationWithMatch(t *testing.T) {
	t.Parallel()
	reader := ecosystemPaginationFixture(10)
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	names, _ := walkEcosystemPages(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&limit=2&match=repo-000*")
	if len(names) != 10 {
		t.Fatalf("walked %v, want all 10 prefix-matching repositories", names)
	}
	reader = ecosystemPaginationFixture(10)
	handler = &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	names, pages := walkEcosystemPages(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&limit=2&match=repo-000[13579]")
	want := []string{"repo-0001", "repo-0003", "repo-0005", "repo-0007", "repo-0009"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("match walk = %v, want %v", names, want)
	}
	for _, page := range pages {
		if got := page["total_count"]; got != float64(5) {
			t.Fatalf("match total_count = %v, want 5 after filtering", got)
		}
	}
}

// TestGetEcosystemDependencyGraphPaginationScopedGrant proves a scoped
// caller's total_count, pages, and cursors never account ungranted
// repositories.
func TestGetEcosystemDependencyGraphPaginationScopedGrant(t *testing.T) {
	t.Parallel()
	reader := ecosystemPaginationFixture(6)
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	granted := []string{"repository:acme/repo-0001", "repository:acme/repo-0003", "repository:acme/repo-0004"}
	auth := AuthContext{Mode: AuthModeScoped, TenantID: "tenant-acme", AllowedRepositoryIDs: granted}
	cursor := ""
	var names []string
	for page := 0; page < 5; page++ {
		target := "/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&limit=2"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := serveEcosystemDependencyGraphScoped(t, handler, target, auth)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
		}
		data := decodeEcosystemDependencyGraph(t, rec)
		if got := data["total_count"]; got != float64(3) {
			t.Fatalf("scoped total_count = %v, want 3 granted repositories only", got)
		}
		repos, _ := data["repositories"].([]any)
		for _, raw := range repos {
			repo, _ := raw.(map[string]any)
			names = append(names, repo["name"].(string))
		}
		hasMore, _ := data["has_more"].(bool)
		if !hasMore {
			break
		}
		cursor, _ = data["next_cursor"].(string)
		if cursor == "" {
			t.Fatal("scoped has_more=true without next_cursor")
		}
	}
	want := []string{"repo-0001", "repo-0003", "repo-0004"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("scoped walk = %v, want %v", names, want)
	}
	for _, call := range reader.calls {
		if !strings.Contains(call.cypher, "$allowed_repository_ids") {
			t.Fatalf("scoped pagination Cypher missing grant: %s", call.cypher)
		}
	}
}

// TestGetEcosystemDependencyGraphRejectsInvalidPaginationParams proves bad
// limit, cursor, and include_edges values fail closed with 400 and no read.
func TestGetEcosystemDependencyGraphRejectsInvalidPaginationParams(t *testing.T) {
	t.Parallel()
	badJSON := base64.RawURLEncoding.EncodeToString([]byte("not-json"))
	missingID, err := json.Marshal(map[string]string{"name": "repo-0001"})
	if err != nil {
		t.Fatalf("marshal cursor fixture: %v", err)
	}
	cases := []string{
		"/api/v0/ecosystem/dependency-graph?limit=0",
		"/api/v0/ecosystem/dependency-graph?limit=-1",
		"/api/v0/ecosystem/dependency-graph?limit=501",
		"/api/v0/ecosystem/dependency-graph?limit=abc",
		"/api/v0/ecosystem/dependency-graph?cursor=@@@not-base64@@@",
		"/api/v0/ecosystem/dependency-graph?cursor=" + badJSON,
		"/api/v0/ecosystem/dependency-graph?cursor=" + base64.RawURLEncoding.EncodeToString(missingID),
		"/api/v0/ecosystem/dependency-graph?include_edges=banana",
	}
	for _, target := range cases {
		reader := ecosystemPaginationFixture(3)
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

// TestGetEcosystemDependencyGraphIncludeEdgesFalseOmitsEdges proves the
// compact projection drops the edges key entirely while keeping the sorted
// dependencies, and the default keeps "edges":[] for an edge-less repo.
func TestGetEcosystemDependencyGraphIncludeEdgesFalseOmitsEdges(t *testing.T) {
	t.Parallel()
	reader := ecosystemPaginationFixture(3)
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&include_edges=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"edges"`) {
		t.Fatalf("include_edges=false must omit the edges key entirely; body=%s", rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	first, _ := repos[0].(map[string]any)
	if first["id"] != "repository:acme/repo-0000" || first["name"] != "repo-0000" || first["repo_slug"] != "acme/repo-0000" {
		t.Fatalf("compact repository = %v, want canonical id/name/slug", first)
	}
	deps, _ := first["dependencies"].([]any)
	if len(deps) != 1 || deps[0] != "repo-0001" {
		t.Fatalf("compact dependencies = %v, want [repo-0001]", deps)
	}

	reader = ecosystemPaginationFixture(3)
	handler = &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec = serveEcosystemDependencyGraph(t, handler, "/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("default status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"edges":[]`) {
		t.Fatalf("default include_edges=true must keep \"edges\":[] for the edge-less repo; body=%s", rec.Body.String())
	}
	data = decodeEcosystemDependencyGraph(t, rec)
	repos, _ = data["repositories"].([]any)
	first, _ = repos[0].(map[string]any)
	edges, _ := first["edges"].([]any)
	if len(edges) != 1 {
		t.Fatalf("default edges = %v, want 1 typed edge", edges)
	}
	edge, _ := edges[0].(map[string]any)
	if edge["target"] != "repo-0001" || edge["target_id"] != "repository:acme/repo-0001" ||
		edge["verb"] != "USES_MODULE" || edge["source_tool"] != "terraform" {
		t.Fatalf("default edge = %v, want target/target_id/verb/source_tool", edge)
	}
}

// TestEcosystemPlatformCypherExcludesConsumerAppSignals is the regression
// test for the live platform-scope over-inclusion: app-level overlay labels
// and ArgoCD/GitHub-consumer DEPLOYS_FROM directions must not classify a
// consumer application repository as platform, while provider-side signals
// stay.
func TestEcosystemPlatformCypherExcludesConsumerAppSignals(t *testing.T) {
	t.Parallel()
	cypher := ecosystemRepositoriesCypher(ecosystemScopePlatform, querycontract.RepositoryAccessFilter{}, ecosystemRepoFilter{}, false)
	for _, forbidden := range []string{"K8sResource", "KustomizeOverlay", "HelmValues", "ecosystemDependencyGraphPlatformVerbs"} {
		if strings.Contains(cypher, forbidden) {
			t.Fatalf("platform Cypher still carries consumer signal %q: %s", forbidden, cypher)
		}
	}
	// No undirected platform-verb membership: every repository edge signal is directional.
	if strings.Contains(cypher, "(r)-[:") && strings.Contains(cypher, "]-(other") {
		t.Fatalf("platform Cypher still uses an undirected repository edge: %s", cypher)
	}
	for _, want := range []string{
		"EXISTS { MATCH (r)-[rel:DISCOVERS_CONFIG_IN]->(other:Repository)",
		"rel.source_tool IN ['argocd', 'flux']",
		"EXISTS { MATCH (other:Repository)-[rel:DISCOVERS_CONFIG_IN]->(r)",
		"rel.source_tool = 'github_actions'",
		"EXISTS { MATCH (r)-[:PROVISIONS_DEPENDENCY_FOR]->(other:Repository)",
		"EXISTS { MATCH (other:Repository)-[:USES_MODULE|READS_CONFIG_FROM]->(r)",
		"EXISTS { MATCH (other:Repository)-[rel:DEPLOYS_FROM]->(r)",
		"rel.source_tool IN ['github_actions', 'terraform', 'terragrunt', 'crossplane']",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("platform Cypher missing directional provider signal %q: %s", want, cypher)
		}
	}
	// The DEPLOYS_FROM provider list excludes consumer directions: argocd
	// and kustomize hubs deploy consumer apps, and a helm values holder
	// points at the consumer app whose image it references. (argocd still
	// appears in the outgoing DISCOVERS_CONFIG_IN control-plane list.)
	deploysIdx := strings.Index(cypher, "[rel:DEPLOYS_FROM]")
	if deploysIdx < 0 {
		t.Fatalf("platform Cypher missing DEPLOYS_FROM branch: %s", cypher)
	}
	deploysBranch := cypher[deploysIdx:]
	if end := strings.Index(deploysBranch, " }"); end >= 0 {
		deploysBranch = deploysBranch[:end]
	}
	for _, excludedTool := range []string{"'argocd'", "'kustomize'", "'helm'"} {
		if strings.Contains(deploysBranch, excludedTool) {
			t.Fatalf("platform DEPLOYS_FROM provider tools must exclude %s: %s", excludedTool, cypher)
		}
	}
	wantLabels := []string{
		"CrossplaneXRD", "CrossplaneComposition", "ArgoCDApplication", "ArgoCDApplicationSet",
		"TerraformResource", "TerraformModule", "TerraformDataSource", "TerragruntConfig", "HelmChart",
	}
	if len(ecosystemDependencyGraphPlatformLabels) != len(wantLabels) {
		t.Fatalf("platform labels = %v, want exactly %v", ecosystemDependencyGraphPlatformLabels, wantLabels)
	}
	for _, label := range wantLabels {
		if !strings.Contains(cypher, fmt.Sprintf("(:%s)", label)) {
			t.Fatalf("platform Cypher missing label %s: %s", label, cypher)
		}
	}
	if !strings.HasPrefix(cypher, "MATCH (r:Repository)") || !strings.Contains(cypher, "ORDER BY name, id") {
		t.Fatalf("platform Cypher must stay anchored and keyset-ordered: %s", cypher)
	}
}
