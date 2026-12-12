// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// F7 (#12644): sibling workload repositories must never leak through a
// shared GitOps hub. #12670 adds the opposite DEPLOYS_FROM semantics (a
// workload consuming a shared chart repository) and edges whose evidence
// cannot place them. The stored graph under test is exactly
//
//	app-a  -[:CORRELATES_DEPLOYABLE_UNIT]-> hub
//	app-b  -[:CORRELATES_DEPLOYABLE_UNIT]-> hub
//	hub    -[:DEPLOYS_FROM {ARGOCD_APPLICATION_SOURCE, HELM_VALUES_REFERENCE}]-> app-a
//	hub    -[:DEPLOYS_FROM {ARGOCD_APPLICATION_SOURCE}]-> app-b
//	hub    -[:DISCOVERS_CONFIG_IN]-> app-a
//	app-a  -[:DEPLOYS_FROM {HELM_CHART_REFERENCE}]-> charts
//	app-b  -[:DEPLOYS_FROM {HELM_CHART_REFERENCE}]-> charts
//	rogue  -[:DEPLOYS_FROM {}]-> app-b   (asserted, no evidence kinds)
//
// Values-only (vhub) and Kustomize-only (khub) hub edges carry no ArgoCD
// kind: a values image reference is a deployer kind, and khub's Kustomize
// resource points at its own app; see siblingHubStoredEdges below.
//
// Changing app-a must report neither hub, app-b, nor charts, on either
// surface. Changing hub impacts both apps (incoming
// CORRELATES_DEPLOYABLE_UNIT, outgoing deployer DEPLOYS_FROM) but not
// charts. Changing charts impacts both consumer apps (incoming consumer
// DEPLOYS_FROM) but not the hub. The unannotated edge is walked in neither
// direction.

type siblingStoredEdge struct {
	from, to, relType string
	kinds             []string
}

var (
	siblingArgoKind  = string(relationships.EvidenceKindArgoCDAppSource)
	siblingHelmKind  = string(relationships.EvidenceKindHelmChart)
	siblingValueKind = string(relationships.EvidenceKindHelmValues)
	// siblingKustomizeKind is a consumer kind a hub can carry toward an app.
	siblingKustomizeKind = string(relationships.EvidenceKindKustomizeResource)
)

var siblingHubStoredEdges = []siblingStoredEdge{
	{"app-a", "hub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"app-b", "hub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"hub", "app-a", "DEPLOYS_FROM", []string{siblingArgoKind, siblingValueKind}},
	{"hub", "app-b", "DEPLOYS_FROM", []string{siblingArgoKind}},
	{"hub", "app-a", "DISCOVERS_CONFIG_IN", nil},
	{"app-a", "charts", "DEPLOYS_FROM", []string{siblingHelmKind}},
	{"app-b", "charts", "DEPLOYS_FROM", []string{siblingHelmKind}},
	{"rogue", "app-b", "DEPLOYS_FROM", []string{}},
	// Values-only hub: the hub's values file sets each app's image, with no
	// ArgoCD kind on the edge; vapp-c has no correlation edge back.
	{"vapp-a", "vhub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"vapp-b", "vhub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"vhub", "vapp-a", "DEPLOYS_FROM", []string{siblingValueKind}},
	{"vhub", "vapp-c", "DEPLOYS_FROM", []string{siblingValueKind}},
	// Kustomize-only hub: the hub overlay pulls kapp-a's remote base.
	{"kapp-a", "khub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"kapp-b", "khub", "CORRELATES_DEPLOYABLE_UNIT", nil},
	{"khub", "kapp-a", "DEPLOYS_FROM", []string{siblingKustomizeKind}},
}

// siblingReachable returns the repositories reachable from start over the
// stored edges whose type is in types, walking stored direction when
// outgoing is true and against it otherwise. It enumerates every
// relationship-unique path up to 5 hops, as the typed *1..5 traversal in the
// emitted Cypher does, and keeps the minimum hop per repository, so a token
// set that mixes directions leaks exactly as production would. The
// DEPLOYS_FROM evidence partition and the incoming hub-own-app rule apply
// only when the emitted Cypher carries the matching predicate, so a query
// that drops either leaks too.
func siblingReachable(start string, cypher string, outgoing bool) []map[string]any {
	types := siblingTraversalTypes(cypher)
	predicate := deploysFromIncomingPathPredicate
	if outgoing {
		predicate = deploysFromOutgoingPathPredicate
	}
	partitioned := strings.Contains(cypher, predicate)
	ownApp := !outgoing && strings.Contains(cypher, deploysFromHubOwnAppClause)
	hops := map[string]int64{start: 0}
	var walk func(node string, path []int)
	walk = func(node string, path []int) {
		if len(path) == 5 {
			return
		}
		for idx, edge := range siblingHubStoredEdges {
			if _, ok := types[edge.relType]; !ok || slices.Contains(path, idx) {
				continue
			}
			from, to := edge.from, edge.to
			if !outgoing {
				from, to = edge.to, edge.from
			}
			if from != node {
				continue
			}
			next := append(slices.Clone(path), idx)
			if partitioned && !siblingEdgeAdmitted(idx, outgoing, ownApp) {
				continue
			}
			if h, seen := hops[to]; !seen || int64(len(next)) < h {
				hops[to] = int64(len(next))
			}
			walk(to, next)
		}
	}
	walk(start, nil)
	rows := []map[string]any{}
	for repo, h := range hops {
		if repo == start {
			continue
		}
		rows = append(rows, map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": h})
	}
	return rows
}

// siblingEdgeAdmitted applies the production per-edge rule to one stored
// edge: the evidence partition (repositoryImpactEdgeAdmitsDirection) and, on
// the incoming walk, the Cypher-only hub-own-app rule
// (deploysFromHubOwnAppClause): a DEPLOYS_FROM edge whose target correlates
// back to its source is not walked incoming.
func siblingEdgeAdmitted(idx int, outgoing, ownApp bool) bool {
	edge := siblingHubStoredEdges[idx]
	if !repositoryImpactEdgeAdmitsDirection(edge.relType, edge.kinds, outgoing) {
		return false
	}
	if outgoing || !ownApp || edge.relType != "DEPLOYS_FROM" {
		return true
	}
	for _, back := range siblingHubStoredEdges {
		if back.relType == "CORRELATES_DEPLOYABLE_UNIT" && back.from == edge.to && back.to == edge.from {
			return false
		}
	}
	return true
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
					return siblingReachable(target, cypher, false), nil
				case strings.Contains(cypher, "]->(a:Repository)"):
					return siblingReachable(target, cypher, true), nil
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

	for target, want := range map[string][]string{
		// Negatives: an app reports neither its hub, its sibling, nor the
		// chart repository it consumes; the unannotated edge stays dark.
		"app-a": {},
		"app-b": {},
		"rogue": {},
		// Positives: the hub deploys both apps (not the chart they consume);
		// the chart repository impacts both consumers (not their hub).
		"hub":    {"app-a", "app-b"},
		"charts": {"app-a", "app-b"},
		// A values image reference deploys the app: the hub impacts every
		// app it sets an image for (vapp-c has no correlation edge), and no
		// app reaches the hub or a sibling through it.
		"vhub":   {"vapp-a", "vapp-b", "vapp-c"},
		"vapp-a": {},
		"vapp-b": {},
		"vapp-c": {},
		// A hub overlay that reads its own app kapp-a's base is a hub edge,
		// not a consumer one: no app reports the hub or a sibling (F7), and
		// the hub still reaches both apps over correlation.
		"kapp-a": {},
		"kapp-b": {},
		"khub":   {"kapp-a", "kapp-b"},
	} {
		got := siblingBlastRepos(t, target)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("blast radius of %s = %v, want %v", target, got, want)
		}
	}
}

func TestChangeSurfaceSiblingAppDoesNotLeakThroughSharedHub(t *testing.T) {
	t.Parallel()

	// Path-filter contract: the hub bounce needs one app->hub edge and one
	// hub->app edge; each branch must reject the other's direction.
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "CORRELATES_DEPLOYABLE_UNIT"}}, false) {
		t.Error("outgoing branch must reject CORRELATES_DEPLOYABLE_UNIT (stored app->hub)")
	}
	hubDeploys := changeSurfaceRelEdge{relType: "DEPLOYS_FROM", evidenceKinds: []string{siblingArgoKind}}
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "CORRELATES_DEPLOYABLE_UNIT"}, hubDeploys}, false) {
		t.Error("outgoing branch must reject the app->hub->sibling bounce path")
	}
	for _, hubEdge := range []changeSurfaceRelEdge{hubDeploys, {relType: "DISCOVERS_CONFIG_IN"}} {
		if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{hubEdge}, true) {
			t.Errorf("consumer branch must reject %s (stored hub->app)", hubEdge.relType)
		}
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{hubEdge}, false) {
			t.Errorf("outgoing branch must accept %s from the hub", hubEdge.relType)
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
			props := map[string]any{"reason": "fixture"}
			if relType == "DEPLOYS_FROM" {
				props["evidence_kinds"] = []any{siblingArgoKind}
			}
			rels = append(rels, map[string]any{"type": relType, "properties": props})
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
