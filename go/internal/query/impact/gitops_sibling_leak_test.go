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

// F7 (#12644): sibling workload repositories must never leak through a
// shared GitOps hub. The stored graph under test is exactly
//
//	app-a -[:CORRELATES_DEPLOYABLE_UNIT]-> hub
//	app-b -[:CORRELATES_DEPLOYABLE_UNIT]-> hub
//	hub   -[:DEPLOYS_FROM]-> app-a, app-b
//	hub   -[:DISCOVERS_CONFIG_IN]-> app-a
//
// Changing app-a must report neither hub nor app-b, on either surface.
// Changing hub impacts both apps: they sit on its incoming
// CORRELATES_DEPLOYABLE_UNIT edges and its outgoing DEPLOYS_FROM edges.

type siblingStoredEdge struct {
	from, to, relType string
}

var siblingHubStoredEdges = []siblingStoredEdge{
	{"app-a", "hub", "CORRELATES_DEPLOYABLE_UNIT"},
	{"app-b", "hub", "CORRELATES_DEPLOYABLE_UNIT"},
	{"hub", "app-a", "DEPLOYS_FROM"},
	{"hub", "app-b", "DEPLOYS_FROM"},
	{"hub", "app-a", "DISCOVERS_CONFIG_IN"},
}

// siblingReachable returns the repositories reachable from start over the
// stored edges whose type is in types, walking stored direction when
// outgoing is true and against it otherwise. It mirrors what the typed
// *1..5 traversal in the emitted Cypher would return on the stored graph,
// so a token set that mixes directions leaks exactly as production would.
func siblingReachable(start string, types map[string]struct{}, outgoing bool) []map[string]any {
	hops := map[string]int64{start: 0}
	frontier := []string{start}
	for depth := int64(1); depth <= 5 && len(frontier) > 0; depth++ {
		var next []string
		for _, node := range frontier {
			for _, edge := range siblingHubStoredEdges {
				if _, ok := types[edge.relType]; !ok {
					continue
				}
				from, to := edge.from, edge.to
				if !outgoing {
					from, to = edge.to, edge.from
				}
				if from != node {
					continue
				}
				if _, seen := hops[to]; !seen {
					hops[to] = depth
					next = append(next, to)
				}
			}
		}
		frontier = next
	}
	rows := []map[string]any{}
	for repo, h := range hops {
		if repo == start {
			continue
		}
		rows = append(rows, map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": h})
	}
	return rows
}

func siblingTraversalTypes(cypher string) map[string]struct{} {
	types := map[string]struct{}{}
	for _, token := range ExtractRelationshipTypeTokens(cypher) {
		types[token] = struct{}{}
	}
	return types
}

func siblingBlastRepos(t *testing.T, target string) []string {
	t.Helper()
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReader{
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "SATISFIED_BY"), strings.Contains(cypher, "CONTAINS]-(tier:Tier)"):
					return []map[string]any{}, nil
				case strings.Contains(cypher, "<-[:"):
					return siblingReachable(target, siblingTraversalTypes(cypher), false), nil
				case strings.Contains(cypher, "]->(a:Repository)"):
					return siblingReachable(target, siblingTraversalTypes(cypher), true), nil
				default:
					t.Fatalf("unexpected cypher: %s", cypher)
					return nil, nil
				}
			},
		},
	}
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

func TestBlastRadiusSiblingAppDoesNotLeakThroughSharedHub(t *testing.T) {
	t.Parallel()

	for _, app := range []string{"app-a", "app-b"} {
		if repos := siblingBlastRepos(t, app); len(repos) != 0 {
			t.Errorf("blast radius of %s leaked through the shared hub: %v, want none (no hub, no sibling)", app, repos)
		}
	}
	hubRepos := siblingBlastRepos(t, "hub")
	if len(hubRepos) != 2 {
		t.Fatalf("blast radius of hub = %v, want [app-a app-b]", hubRepos)
	}
	seen := map[string]bool{}
	for _, repo := range hubRepos {
		seen[repo] = true
	}
	if !seen["app-a"] || !seen["app-b"] || seen["hub"] {
		t.Fatalf("blast radius of hub = %v, want exactly app-a and app-b", hubRepos)
	}
}

func TestChangeSurfaceSiblingAppDoesNotLeakThroughSharedHub(t *testing.T) {
	t.Parallel()

	// Path-filter contract: the hub bounce needs one app->hub edge and one
	// hub->app edge; each branch must reject the other's direction.
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "CORRELATES_DEPLOYABLE_UNIT"}}, false) {
		t.Error("outgoing branch must reject CORRELATES_DEPLOYABLE_UNIT (stored app->hub)")
	}
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "CORRELATES_DEPLOYABLE_UNIT"}, {relType: "DEPLOYS_FROM"}}, false) {
		t.Error("outgoing branch must reject the app->hub->sibling bounce path")
	}
	for _, hubEdge := range []string{"DEPLOYS_FROM", "DISCOVERS_CONFIG_IN"} {
		if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: hubEdge}}, true) {
			t.Errorf("consumer branch must reject %s (stored hub->app)", hubEdge)
		}
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: hubEdge}}, false) {
			t.Errorf("outgoing branch must accept %s from the hub", hubEdge)
		}
	}
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "CORRELATES_DEPLOYABLE_UNIT"}}, true) {
		t.Error("consumer branch must accept CORRELATES_DEPLOYABLE_UNIT into the hub")
	}

	// Handler level: the graph reads return the rows the stored topology
	// produces for app-a (hub over CORRELATES_DEPLOYABLE_UNIT, app-b over
	// the two-hop bounce, hub again over incoming DEPLOYS_FROM). None may
	// survive into find_change_surface(app-a).
	row := func(id, name string, depth int64, relTypes ...string) map[string]any {
		rels := make([]any, 0, len(relTypes))
		for _, relType := range relTypes {
			rels = append(rels, map[string]any{"type": relType, "properties": map[string]any{"reason": "fixture"}})
		}
		return map[string]any{
			"id": id, "name": name, "labels": []any{"Repository"}, "repo_id": id, "depth": depth, "rels": rels,
		}
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY"):
				return []map[string]any{}, nil
			case strings.Contains(cypher, "<-[:"):
				if strings.Contains(cypher, "*1..1") {
					return []map[string]any{row("repository:hub", "hub", 1, "DEPLOYS_FROM")}, nil
				}
				return []map[string]any{}, nil
			case strings.Contains(cypher, "*1..1"):
				return []map[string]any{row("repository:hub", "hub", 1, "CORRELATES_DEPLOYABLE_UNIT")}, nil
			case strings.Contains(cypher, "*2..2"):
				return []map[string]any{row("repository:app-b", "app-b", 2, "CORRELATES_DEPLOYABLE_UNIT", "DEPLOYS_FROM")}, nil
			default:
				return []map[string]any{}, nil
			}
		},
	}}
	target := ChangeSurfaceTargetCandidate{
		ID: "repository:app-a", Name: "app-a", Labels: []string{"Repository"}, RepoID: "repository:app-a",
	}
	entries, _, err := handler.FindChangeSurfaceImpactRows(
		t.Context(), target, "", 2, 10, querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows() error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("find_change_surface(app-a) leaked through the shared hub: %#v, want no hub and no app-b", entries)
	}
}

// The Crossplane branch answers truncation from the distinct consumer
// repositories in its raw rows, like the sibling branches answer from raw
// counts: three distinct consumers against a limit of two truncates, even
// though the post-filter page is what the caller trims.
func TestChangeSurfaceCrossplaneTruncationCountsDistinctConsumers(t *testing.T) {
	t.Parallel()

	claimRow := func(id string) map[string]any {
		return map[string]any{
			"id": id, "name": id, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(1),
			"rels": []any{map[string]any{"type": "SATISFIED_BY", "properties": map[string]any{"reason": "fixture"}}},
		}
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "SATISFIED_BY") {
				return []map[string]any{
					claimRow("repository:tenant-a"),
					claimRow("repository:tenant-b"),
					claimRow("repository:tenant-c"),
				}, nil
			}
			return []map[string]any{}, nil
		},
	}}
	target := ChangeSurfaceTargetCandidate{
		ID: "repository:xrd-owner", Name: "xrd-owner", Labels: []string{"Repository"}, RepoID: "repository:xrd-owner",
	}
	rows, truncated, err := handler.changeSurfaceTraversalRows(
		t.Context(), target, "", 1, 2, querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if err != nil {
		t.Fatalf("changeSurfaceTraversalRows() error = %v", err)
	}
	if !truncated {
		t.Fatalf("three distinct crossplane consumers over limit 2 must report truncated=true: %#v", rows)
	}
}
