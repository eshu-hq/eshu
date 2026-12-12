// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// gitopsHubBlastGraph fakes the graph reads behind a repository blast-radius
// request for a GitOps hub repository (iac-eks-argocd shape): consumer
// repositories reach the hub through incoming GitOps/IaC edges, deployment
// targets sit on the hub's outgoing edges, and Crossplane claim repositories
// reach it through the XRD it defines. Rows key off the widened traversal
// shapes, so the pre-fix DEPENDS_ON-only queries match nothing here.
func gitopsHubBlastGraph(t *testing.T) graph.FakeGraphReader {
	t.Helper()
	return graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY") && strings.Contains(cypher, "s.name CONTAINS"):
				return []map[string]any{
					{"repo": "tenant-claims", "repo_id": "repo-tenant-claims", "hops": int64(1), "claim": "db-claim"},
				}, nil
			case strings.Contains(cypher, "<-[:DEPENDS_ON|USES_MODULE"):
				return []map[string]any{
					{"repo": "orders-api", "repo_id": "repo-orders", "hops": int64(1)},
					{"repo": "iac-eks-argocd", "repo_id": "repo-hub", "hops": int64(2)},
				}, nil
			case strings.Contains(cypher, "-[:DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR") && strings.Contains(cypher, "]->(a:Repository)"):
				return []map[string]any{
					{"repo": "orders-api", "repo_id": "repo-orders", "hops": int64(2)},
					{"repo": "platform-addons", "repo_id": "repo-addons", "hops": int64(1)},
				}, nil
			case strings.Contains(cypher, "CONTAINS]-(tier:Tier)"):
				return []map[string]any{}, nil
			default:
				t.Fatalf("unexpected cypher: %s", cypher)
				return nil, nil
			}
		},
	}
}

func TestBlastRadiusGitOpsHubRepositorySurfacesConsumersTargetsAndClaims(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Neo4j: gitopsHubBlastGraph(t)}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/blast-radius",
		bytes.NewBufferString(`{"target":"iac-eks-argocd","target_type":"repository"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		AffectedCount int `json:"affected_count"`
		Affected      []struct {
			Repo string `json:"repo"`
			Hops int    `json:"hops"`
		} `json:"affected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, w.Body.String())
	}
	// orders-api (incoming, hop 1 wins over outgoing hop 2), platform-addons
	// (outgoing target), tenant-claims (Crossplane consumer). The hub itself
	// (reached through a 2-hop cycle) must be excluded.
	if resp.AffectedCount != 3 {
		t.Fatalf("affected_count = %d, want 3 (body %s)", resp.AffectedCount, w.Body.String())
	}
	wantOrder := []string{"orders-api", "platform-addons", "tenant-claims"}
	for i, want := range wantOrder {
		if got := resp.Affected[i].Repo; got != want {
			t.Fatalf("affected[%d] = %q, want %q (deterministic hops, repo order)", i, got, want)
		}
	}
	if got := resp.Affected[0].Hops; got != 1 {
		t.Fatalf("orders-api hops = %d, want 1 (min hop across directions)", got)
	}
}

func TestBlastRadiusRepositoryQueriesTraverseGitOpsEdgeSet(t *testing.T) {
	t.Parallel()

	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	// Directional sets (see incoming/outgoingRepositoryImpactEdgeTypes):
	// incoming reads follow consumer->provider edges backwards, outgoing
	// reads follow provider/hub edges forwards. Neither set may borrow the
	// other's direction-only types.
	queries := map[string]struct {
		query string
		want  map[string]struct{}
	}{
		"repository incoming": {BlastRadiusRepositoryQuery(unscoped), incomingRepositoryImpactEdgeTypes},
		"repository outgoing": {BlastRadiusRepositoryOutgoingQuery(unscoped), outgoingRepositoryImpactEdgeTypes},
		"dependents incoming": {blastRadiusDependentsByIDQuery(unscoped), incomingRepositoryImpactEdgeTypes},
		"dependents outgoing": {BlastRadiusDependentsOutgoingByIDQuery(unscoped), outgoingRepositoryImpactEdgeTypes},
	}
	for name, tc := range queries {
		q := tc.query
		got := map[string]struct{}{}
		for _, token := range ExtractRelationshipTypeTokens(q) {
			got[token] = struct{}{}
		}
		if len(got) != len(tc.want) {
			t.Errorf("%s query traverses %v, want exactly %v: %s", name, got, tc.want, q)
		}
		for edge := range tc.want {
			if _, ok := got[edge]; !ok {
				t.Errorf("%s query must traverse %s: %s", name, edge, q)
			}
		}
		for edge := range got {
			if _, ok := tc.want[edge]; !ok {
				t.Errorf("%s query must not traverse %s in this direction: %s", name, edge, q)
			}
		}
		if !strings.Contains(q, "*1..5") || !strings.Contains(q, "min(length(path)) AS hops") {
			t.Errorf("%s query must keep bounded typed traversal with min-hop: %s", name, q)
		}
		if !strings.Contains(q, "ORDER BY hops, repo, repo_id") {
			t.Errorf("%s query must order deterministically by hops, repo, repo_id: %s", name, q)
		}
		if !strings.Contains(q, "a <> s") {
			t.Errorf("%s query must exclude the anchor repository itself: %s", name, q)
		}
	}
	xrd := BlastRadiusRepositoryCrossplaneQuery(unscoped)
	for _, want := range []string{"REPO_CONTAINS", "CrossplaneXRD", "SATISFIED_BY", "K8sResource", "min(claim.name) AS claim", "impacted <> s"} {
		if !strings.Contains(xrd, want) {
			t.Errorf("repository crossplane query must contain %q: %s", want, xrd)
		}
	}
}

func TestChangeSurfaceRepositoryConsumersTraverseGitOpsEdgeSet(t *testing.T) {
	t.Parallel()

	// The consumers read traverses exactly the shared incoming set; its
	// token set must match incomingRepositoryImpactEdgeTypes, so blast
	// radius and change surface cannot drift apart directionally.
	got := map[string]struct{}{}
	for _, token := range ExtractRelationshipTypeTokens(changeSurfaceRepositoryConsumersCypher) {
		got[token] = struct{}{}
	}
	if len(got) != len(incomingRepositoryImpactEdgeTypes) {
		t.Errorf("consumers cypher traverses %v, want exactly the incoming set %v", got, incomingRepositoryImpactEdgeTypes)
	}
	for edge := range incomingRepositoryImpactEdgeTypes {
		if _, ok := got[edge]; !ok {
			t.Errorf("consumers cypher must traverse %s: %s", edge, changeSurfaceRepositoryConsumersCypher)
		}
	}
	if strings.Contains(changeSurfaceRepositoryConsumersCypher, "PROVISIONS_DEPENDENCY_FOR") {
		t.Errorf("consumers cypher must not traverse provider->consumer PROVISIONS_DEPENDENCY_FOR incoming: %s", changeSurfaceRepositoryConsumersCypher)
	}
	// Consumer branch accepts the incoming set; the outgoing branch rejects
	// pure upstream dependency edges but allows the hub/provider edges of
	// the outgoing set.
	// DEPLOYS_FROM sits in both sets, partitioned per edge by its
	// evidence_kinds (#12670): each branch sees the kinds it admits.
	for edge := range incomingRepositoryImpactEdgeTypes {
		rel := changeSurfaceRelEdge{relType: edge, evidenceKinds: deploysFromConsumerEvidenceKinds[:1]}
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{rel}, true) {
			t.Errorf("consumer branch must accept %s paths", edge)
		}
	}
	for edge := range outgoingRepositoryImpactEdgeTypes {
		rel := changeSurfaceRelEdge{relType: edge, evidenceKinds: deploysFromDeployerEvidenceKinds[:1]}
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{rel}, false) {
			t.Errorf("outgoing branch must accept %s paths", edge)
		}
	}
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "USES_MODULE"}}, false) {
		t.Error("outgoing branch must reject upstream USES_MODULE paths")
	}
	// Crossplane consumer rows are admitted on the consumer branch.
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "SATISFIED_BY"}}, true) {
		t.Error("consumer branch must accept SATISFIED_BY consumer paths")
	}
}

// TestBlastRadiusIsolatedRepositoryStaysZero is the negative case: a
// repository with no dependency, GitOps, or Crossplane edges still reports
// affected_count 0 rather than a fabricated surface.
func TestBlastRadiusIsolatedRepositoryStaysZero(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReader{
			RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return []map[string]any{}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/blast-radius",
		bytes.NewBufferString(`{"target":"isolated-repo","target_type":"repository"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"affected_count":0`)) {
		t.Fatalf("isolated repository must report affected_count 0: %s", w.Body.String())
	}
}

// TestChangeSurfaceGitOpsConsumerAndCrossplaneRowsSurface proves the merged
// change-surface traversal returns a GitOps consumer reached through an
// incoming CORRELATES_DEPLOYABLE_UNIT edge (stored app->hub, so the app
// consuming the changed hub sits incoming) and a Crossplane claim consumer
// reached through the XRD linkage, both of which the DEPENDS_ON-only
// consumers read missed.
func TestChangeSurfaceGitOpsConsumerAndCrossplaneRowsSurface(t *testing.T) {
	t.Parallel()

	row := func(id, name, relType string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(1),
			"rels": []any{map[string]any{"type": relType, "properties": map[string]any{"reason": "fixture"}}},
		}
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY"):
				claim := row("repository:tenant-claims", "tenant-claims", "SATISFIED_BY")
				claim["rels"] = []any{
					map[string]any{"type": "REPO_CONTAINS", "properties": map[string]any{}},
					map[string]any{"type": "SATISFIED_BY", "properties": map[string]any{"reason": "fixture"}},
				}
				return []map[string]any{claim}, nil
			case strings.Contains(cypher, "<-[:DEPENDS_ON|USES_MODULE"):
				if strings.Contains(cypher, "*1..1") {
					return []map[string]any{row("repository:workload-orders", "workload-orders", "CORRELATES_DEPLOYABLE_UNIT")}, nil
				}
				return []map[string]any{}, nil
			default:
				return []map[string]any{}, nil
			}
		},
	}}
	target := ChangeSurfaceTargetCandidate{
		ID:     "repository:iac-eks-addons",
		Name:   "iac-eks-addons",
		Labels: []string{"Repository"},
		RepoID: "repository:iac-eks-addons",
	}
	rows, _, err := handler.FindChangeSurfaceImpactRows(
		t.Context(), target, "", 4, 10, querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows() error = %v", err)
	}
	ids := map[string]bool{}
	for _, r := range rows {
		ids[querycontract.StringVal(r, "id")] = true
	}
	if !ids["repository:workload-orders"] {
		t.Fatalf("gitops consumer repository missing from change surface: %#v", rows)
	}
	if !ids["repository:tenant-claims"] {
		t.Fatalf("crossplane consumer repository missing from change surface: %#v", rows)
	}
	if ids["repository:iac-eks-addons"] {
		t.Fatalf("change surface must not include the anchor repository itself: %#v", rows)
	}
}

// directionalBlastGraph simulates a graph holding exactly
// orders-api -[:DEPENDS_ON|USES_MODULE|READS_CONFIG_FROM]-> shared-lib and
// terraform-stack -[:PROVISIONS_DEPENDENCY_FOR]-> search-api by serving a row
// only when the emitted Cypher would actually traverse that stored edge in
// that direction. A traversal that lists a consumer->provider edge type on
// its outgoing read (or PROVISIONS_DEPENDENCY_FOR on its incoming read)
// therefore leaks the wrong repository into the result.
func directionalBlastGraph(t *testing.T, target string) graph.FakeGraphReader {
	t.Helper()
	return graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY"), strings.Contains(cypher, "CONTAINS]-(tier:Tier)"):
				return []map[string]any{}, nil
			case strings.Contains(cypher, "<-[:"):
				// Incoming read anchored at the target: search-api must not
				// reach terraform-stack backwards along PROVISIONS_DEPENDENCY_FOR.
				if target == "search-api" && strings.Contains(cypher, "PROVISIONS_DEPENDENCY_FOR") {
					return []map[string]any{{"repo": "terraform-stack", "repo_id": "repo-stack", "hops": int64(1)}}, nil
				}
				return []map[string]any{}, nil
			case strings.Contains(cypher, "]->(a:Repository)"):
				// Outgoing read anchored at the target: orders-api must not
				// walk its own upstream dependency edges to shared-lib, while
				// terraform-stack legitimately reaches search-api.
				if target == "orders-api" {
					for _, upstream := range []string{"DEPENDS_ON", "USES_MODULE", "READS_CONFIG_FROM"} {
						if strings.Contains(cypher, upstream) {
							return []map[string]any{{"repo": "shared-lib", "repo_id": "repo-lib", "hops": int64(1)}}, nil
						}
					}
				}
				if target == "terraform-stack" && strings.Contains(cypher, "PROVISIONS_DEPENDENCY_FOR") {
					return []map[string]any{{"repo": "search-api", "repo_id": "repo-search", "hops": int64(1)}}, nil
				}
				return []map[string]any{}, nil
			default:
				t.Fatalf("unexpected cypher: %s", cypher)
				return nil, nil
			}
		},
	}
}

func blastRadiusRepos(t *testing.T, target string) []string {
	t.Helper()
	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Neo4j: directionalBlastGraph(t, target)}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/blast-radius",
		bytes.NewBufferString(`{"target":"`+target+`","target_type":"repository"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Affected []struct {
			Repo string `json:"repo"`
		} `json:"affected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, w.Body.String())
	}
	repos := make([]string, 0, len(resp.Affected))
	for _, affected := range resp.Affected {
		repos = append(repos, affected.Repo)
	}
	return repos
}

// F1: orders-api depends on shared-lib (consumer->provider), so changing
// orders-api must never report its upstream shared-lib as impacted.
func TestBlastRadiusDoesNotReportUpstreamDependencyAsImpacted(t *testing.T) {
	t.Parallel()
	if repos := blastRadiusRepos(t, "orders-api"); len(repos) != 0 {
		t.Fatalf("blast radius of orders-api leaked upstream repositories %v, want none", repos)
	}
}

// F2: PROVISIONS_DEPENDENCY_FOR is stored provider->consumer, so changing
// terraform-stack impacts search-api, but changing search-api must not
// report terraform-stack.
func TestBlastRadiusProvisionsDependencyForDirection(t *testing.T) {
	t.Parallel()
	if repos := blastRadiusRepos(t, "terraform-stack"); len(repos) != 1 || repos[0] != "search-api" {
		t.Fatalf("blast radius of terraform-stack = %v, want [search-api]", repos)
	}
	if repos := blastRadiusRepos(t, "search-api"); len(repos) != 0 {
		t.Fatalf("blast radius of search-api leaked its provisioner %v, want none", repos)
	}
}

// F1/F2: change surface follows the same directions. The consumers branch
// admits only the incoming set (never PROVISIONS_DEPENDENCY_FOR); the
// outgoing branch rejects the pure upstream edges and admits the
// provider/hub edges.
func TestChangeSurfaceDirectionalEdgeSets(t *testing.T) {
	t.Parallel()
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "PROVISIONS_DEPENDENCY_FOR"}}, true) {
		t.Error("consumer branch must reject PROVISIONS_DEPENDENCY_FOR (stored provider->consumer)")
	}
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "PROVISIONS_DEPENDENCY_FOR"}}, false) {
		t.Error("outgoing branch must accept PROVISIONS_DEPENDENCY_FOR from the provider")
	}
	for _, upstream := range []string{"DEPENDS_ON", "USES_MODULE", "READS_CONFIG_FROM"} {
		if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: upstream}}, false) {
			t.Errorf("outgoing branch must reject upstream %s paths", upstream)
		}
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: upstream}}, true) {
			t.Errorf("consumer branch must accept incoming %s paths", upstream)
		}
	}
	// Handler level: find_change_surface(orders-api) must not report its
	// upstream shared-lib even when the outgoing walk reaches it over
	// DEPENDS_ON/USES_MODULE/READS_CONFIG_FROM.
	for _, upstream := range []string{"DEPENDS_ON", "USES_MODULE", "READS_CONFIG_FROM"} {
		handler := &Handler{Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "SATISFIED_BY") || strings.Contains(cypher, "<-[:") || !strings.Contains(cypher, "*1..1") {
				return []map[string]any{}, nil
			}
			return []map[string]any{{
				"id": "repository:shared-lib", "name": "shared-lib", "labels": []any{"Repository"}, "repo_id": "repository:shared-lib", "depth": int64(1),
				"rels": []any{map[string]any{"type": upstream, "properties": map[string]any{"reason": "fixture"}}},
			}}, nil
		}}}
		target := ChangeSurfaceTargetCandidate{ID: "repository:orders-api", Name: "orders-api", Labels: []string{"Repository"}, RepoID: "repository:orders-api"}
		entries, _, err := handler.FindChangeSurfaceImpactRows(t.Context(), target, "", 1, 10, querycontract.RepositoryAccessFilter{AllScopes: true})
		if err != nil {
			t.Fatalf("FindChangeSurfaceImpactRows(%s) error = %v", upstream, err)
		}
		if len(entries) != 0 {
			t.Errorf("find_change_surface(orders-api) leaked upstream shared-lib via %s: %#v", upstream, entries)
		}
	}
}

// F3: the Crossplane consumers read aggregates per impacted repository
// before LIMIT and projects only the SATISFIED_BY edge, so a repository
// holding many claims occupies one slot and leaks no structural hop.
func TestChangeSurfaceCrossplaneDedupsConsumerRepoAndStripsStructuralHops(t *testing.T) {
	t.Parallel()

	for _, want := range []string{"collect(sat) as rels", "min(claim.name) as claim"} {
		if !strings.Contains(changeSurfaceCrossplaneConsumersCypher, want) {
			t.Errorf("crossplane consumers cypher must aggregate per impacted repo via %q before LIMIT: %s", want, changeSurfaceCrossplaneConsumersCypher)
		}
	}
	if strings.Contains(changeSurfaceCrossplaneConsumersCypher, "relationships(path)") {
		t.Errorf("crossplane consumers cypher must project only SATISFIED_BY, not relationships(path): %s", changeSurfaceCrossplaneConsumersCypher)
	}

	claimRow := func(id, name string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(1),
			"rels": []any{
				map[string]any{"type": "REPO_CONTAINS", "properties": map[string]any{}},
				map[string]any{"type": "CONTAINS", "properties": map[string]any{}},
				map[string]any{"type": "SATISFIED_BY", "properties": map[string]any{"reason": "fixture"}},
			},
		}
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "SATISFIED_BY") {
				// One consumer with three claims plus a second consumer:
				// unaggregated this is 4 rows against a limit of 2.
				return []map[string]any{
					claimRow("repository:tenant-claims", "tenant-claims"),
					claimRow("repository:tenant-claims", "tenant-claims"),
					claimRow("repository:tenant-claims", "tenant-claims"),
					claimRow("repository:other-claims", "other-claims"),
				}, nil
			}
			return []map[string]any{}, nil
		},
	}}
	target := ChangeSurfaceTargetCandidate{
		ID:     "repository:xrd-owner",
		Name:   "xrd-owner",
		Labels: []string{"Repository"},
		RepoID: "repository:xrd-owner",
	}
	access := querycontract.RepositoryAccessFilter{AllScopes: true}

	rows, truncated, err := handler.changeSurfaceTraversalRows(t.Context(), target, "", 1, 2, access)
	if err != nil {
		t.Fatalf("changeSurfaceTraversalRows() error = %v", err)
	}
	if truncated {
		t.Fatal("deduped crossplane consumers must not report truncated=true")
	}
	ids := map[string]int{}
	for _, r := range rows {
		ids[querycontract.StringVal(r, "id")]++
	}
	if len(rows) != 2 || ids["repository:tenant-claims"] != 1 || ids["repository:other-claims"] != 1 {
		t.Fatalf("crossplane consumers = %#v, want one row per consumer repo", rows)
	}

	entries, _, err := handler.FindChangeSurfaceImpactRows(t.Context(), target, "", 1, 10, access)
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows() error = %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("impact entries = %d, want 2 (one SATISFIED_BY per consumer repo): %#v", len(entries), entries)
	}
	for _, entry := range entries {
		if got := querycontract.StringVal(entry, "rel_type"); got != "SATISFIED_BY" {
			t.Errorf("provenance rel_type = %q, want only SATISFIED_BY (no REPO_CONTAINS/CONTAINS leak)", got)
		}
	}
}
