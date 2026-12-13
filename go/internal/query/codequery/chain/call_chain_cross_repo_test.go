// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/chain"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// TestMain registers the call-chain capability row the moved HTTP tests drive
// through. Production registers it from root package query's
// contract_capability_matrix.go init(), which this package's test binary does
// not import (root imports the leaves, so that would be an import cycle).
// Without the row every handler answers 501 unsupported_capability. The
// values mirror that matrix entry.
func TestMain(m *testing.M) {
	authoritative := querycontract.TruthLevelExact
	fullStack := querycontract.TruthLevelExact
	production := querycontract.TruthLevelExact
	querycontract.SetCapabilitySupport("call_graph.call_chain_path", querycontract.CapabilitySupport{
		LocalAuthoritativeMax: &authoritative,
		LocalFullStackMax:     &fullStack,
		ProductionMax:         &production,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	})
	os.Exit(m.Run())
}

// newChainRouteRequest builds an envelope-accepting POST request for the
// call-chain route, carrying auth as the request's AuthContext when non-nil
// (nil means an unscoped shared-key caller).
func newChainRouteRequest(t *testing.T, body map[string]any, authCtx *auth.AuthContext) *http.Request {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal(body) error = %v, want nil", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/call-chain", bytes.NewReader(payload))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if authCtx != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *authCtx))
	}
	return req
}

// chainReachabilityContentStore answers entity-name resolution from a fixture
// map so the reachability disambiguation path can be driven through the route.
// It embeds the shared port double for the rest of the content port.
type chainReachabilityContentStore struct {
	content.FakePortContentStore
	byName map[string][]querycontract.EntityContent
}

func (s chainReachabilityContentStore) SearchEntitiesByName(
	_ context.Context,
	_ string,
	_ string,
	name string,
	_ int,
) ([]querycontract.EntityContent, error) {
	return s.byName[name], nil
}

// chainOneHopCaptureGraph records every statement the handler issues. The
// candidate one-hop read resolves the ambiguous start below onto its target;
// the shortestPath read answers nothing, so the route still succeeds.
type chainOneHopCaptureGraph struct {
	statements []string
	params     []map[string]any
}

func (g *chainOneHopCaptureGraph) Run(
	_ context.Context,
	cypher string,
	params map[string]any,
) ([]map[string]any, error) {
	g.statements = append(g.statements, cypher)
	g.params = append(g.params, params)
	if strings.Contains(cypher, "-[:CALLS]->(target)") && !strings.Contains(cypher, "shortestPath(") {
		if sourceID, _ := params["source_id"].(string); sourceID == "entity:ambig-a" {
			return []map[string]any{{
				"id": "entity:target", "name": "TargetEnd", "labels": []any{"Function"},
			}}, nil
		}
	}
	return nil, nil
}

func (g *chainOneHopCaptureGraph) RunSingle(
	ctx context.Context,
	cypher string,
	params map[string]any,
) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestBuildCallChainCypherCrossRepoUsesEndpointRepositorySelectors(t *testing.T) {
	t.Parallel()

	cypher, params := chain.BuildCallChainCypher(chain.Request{
		StartEntityID: "entity:api-handler",
		EndEntityID:   "entity:billing-charge",
		CrossRepo:     true,
		StartRepoID:   "repo:api",
		EndRepoID:     "repo:billing",
		MaxDepth:      4,
	}, querycontract.GraphBackendNeo4j, querycontract.RepositoryAccessFilter{AllScopes: true})

	for _, fragment := range []string{
		"start.repo_id = $start_repo_id",
		"end.repo_id = $end_repo_id",
		"(()-[:CALLS]->(node) WHERE coalesce(node.repo_id, '') IN $traversal_repo_ids){1,4}",
		"SKIP $offset",
		"LIMIT $limit",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("cross-repo call-chain cypher missing %q:\n%s", fragment, cypher)
		}
	}
	if got, want := params["start_repo_id"], "repo:api"; got != want {
		t.Fatalf("params[start_repo_id] = %#v, want %#v", got, want)
	}
	if got, want := params["end_repo_id"], "repo:billing"; got != want {
		t.Fatalf("params[end_repo_id] = %#v, want %#v", got, want)
	}
	if got, want := params["traversal_repo_ids"], []string{"repo:api", "repo:billing"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("params[traversal_repo_ids] = %#v, want %#v", got, want)
	}
	if _, ok := params["repo_id"]; ok {
		t.Fatalf("params[repo_id] present for cross-repo endpoint selectors: %#v", params)
	}
}

func TestBuildCallChainCypherCrossRepoUsesRepoIDAsMissingEndpointFallback(t *testing.T) {
	t.Parallel()

	cypher, params := chain.BuildCallChainCypher(chain.Request{
		StartEntityID: "entity:api-handler",
		EndEntityID:   "entity:billing-charge",
		CrossRepo:     true,
		StartRepoID:   "repo:api",
		RepoID:        "repo:billing",
		MaxDepth:      4,
	}, querycontract.GraphBackendNeo4j, querycontract.RepositoryAccessFilter{AllScopes: true})

	for _, fragment := range []string{
		"start.repo_id = $start_repo_id",
		"end.repo_id = $end_repo_id",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("cross-repo fallback cypher missing %q:\n%s", fragment, cypher)
		}
	}
	if got, want := params["start_repo_id"], "repo:api"; got != want {
		t.Fatalf("params[start_repo_id] = %#v, want %#v", got, want)
	}
	if got, want := params["end_repo_id"], "repo:billing"; got != want {
		t.Fatalf("params[end_repo_id] = %#v, want %#v", got, want)
	}
	if _, ok := params["repo_id"]; ok {
		t.Fatalf("params[repo_id] present for cross-repo fallback selectors: %#v", params)
	}
}

func TestBuildCallChainCypherRepoScopedFiltersEveryPathNode(t *testing.T) {
	t.Parallel()

	cypher, params := chain.BuildCallChainCypher(chain.Request{
		StartEntityID: "entity:start",
		EndEntityID:   "entity:end",
		RepoID:        "repo:billing",
		MaxDepth:      4,
	}, querycontract.GraphBackendNeo4j, querycontract.RepositoryAccessFilter{AllScopes: true})

	for _, fragment := range []string{
		"start.repo_id = $repo_id",
		"end.repo_id = $repo_id",
		"(()-[:CALLS]->(node) WHERE coalesce(node.repo_id, '') = $repo_id){1,4}",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("repo-scoped call-chain cypher missing %q:\n%s", fragment, cypher)
		}
	}
	if got, want := params["repo_id"], "repo:billing"; got != want {
		t.Fatalf("params[repo_id] = %#v, want %#v", got, want)
	}
}

// TestCallChainCandidateOneHopRowsRepoScopedFiltersTargetRepository proves the
// candidate one-hop read the reachability disambiguation issues binds the
// request's traversal repositories. It used to call the handler method
// directly; the method is unexported and unreachable from this leaf's external
// test package, so the proof now drives the same read through the route: an
// ambiguous start name forces the reachability path, and the capture graph
// judges the statement the handler actually issued.
func TestCallChainCandidateOneHopRowsRepoScopedFiltersTargetRepository(t *testing.T) {
	t.Parallel()

	graph := &chainOneHopCaptureGraph{}
	content := &chainReachabilityContentStore{
		byName: map[string][]querycontract.EntityContent{
			"AmbigStart": {
				{EntityID: "entity:ambig-a", EntityName: "AmbigStart", EntityType: "Function", RepoID: codeGrantGrantedRepo, RelativePath: "internal/a.go"},
				{EntityID: "entity:ambig-b", EntityName: "AmbigStart", EntityType: "Function", RepoID: codeGrantGrantedRepo, RelativePath: "internal/b.go"},
			},
			"TargetEnd": {
				{EntityID: "entity:target", EntityName: "TargetEnd", EntityType: "Function", RepoID: codeGrantGrantedRepo, RelativePath: "internal/target.go"},
			},
		},
	}
	handler := &codequery.CodeHandler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j:   graph,
		Content: content,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	authCtx := testutil.CodeGrantScopedAuthContext([]string{codeGrantGrantedRepo})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, newChainRouteRequest(t, map[string]any{
		"start": "AmbigStart", "end": "TargetEnd",
		"repo_id": codeGrantGrantedRepo, "max_depth": 3,
	}, &authCtx))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}

	oneHop := 0
	for i, statement := range graph.statements {
		if !strings.Contains(statement, "-[:CALLS]->(target)") || strings.Contains(statement, "shortestPath(") {
			continue
		}
		oneHop++
		if !strings.Contains(statement, "coalesce(target.repo_id, '') IN $traversal_repo_ids") {
			t.Fatalf("candidate one-hop cypher missing repo filter:\n%s", statement)
		}
		if got, want := graph.params[i]["traversal_repo_ids"], []string{codeGrantGrantedRepo}; !reflect.DeepEqual(got, want) {
			t.Fatalf("params[traversal_repo_ids] = %#v, want %#v", got, want)
		}
	}
	if oneHop == 0 {
		t.Fatalf("the disambiguation issued no candidate one-hop read: %v", graph.statements)
	}
}

func TestHandleCallChainRejectsEndpointRepositorySelectorsWithoutCrossRepo(t *testing.T) {
	t.Parallel()

	handler := &codequery.CodeHandler{}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/call-chain",
		bytes.NewBufferString(`{"start_entity_id":"entity:a","end_entity_id":"entity:b","start_repo_id":"repo:a","end_repo_id":"repo:b"}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "start_repo_id and end_repo_id require cross_repo") {
		t.Fatalf("body = %q, want endpoint selector validation", w.Body.String())
	}
}

func TestHandleCallChainRejectsCrossRepoExactIDsWithoutEndpointRepositories(t *testing.T) {
	t.Parallel()

	handler := &codequery.CodeHandler{}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/call-chain",
		bytes.NewBufferString(`{"start_entity_id":"entity:a","end_entity_id":"entity:b","cross_repo":true}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "cross_repo call-chain traversal requires start_repo_id or repo_id") {
		t.Fatalf("body = %q, want endpoint repository validation", w.Body.String())
	}
}

func TestHandleCallChainRejectsCrossRepoEndpointSelectorOutsideGrant(t *testing.T) {
	t.Parallel()

	handler := &codequery.CodeHandler{}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/call-chain",
		bytes.NewBufferString(`{"start_entity_id":"entity:a","end_entity_id":"entity:b","cross_repo":true,"start_repo_id":"repo-team-a","end_repo_id":"repo-team-b"}`),
	)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "repo-team-b") {
		t.Fatalf("body = %q, want denied repository selector", w.Body.String())
	}
}

func TestHandleCallChainPaginationAndBounds(t *testing.T) {
	t.Parallel()

	var capturedCypher string
	var capturedParams map[string]any
	handler := &codequery.CodeHandler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: &fakeCallChainPaginationGraph{
			run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				capturedCypher = cypher
				capturedParams = params
				return []map[string]any{
					{"depth": int64(1), "chain": []any{map[string]any{"id": "a", "name": "a"}}},
					{"depth": int64(2), "chain": []any{map[string]any{"id": "a", "name": "a"}, map[string]any{"id": "b", "name": "b"}}},
					{"depth": int64(3), "chain": []any{map[string]any{"id": "a", "name": "a"}, map[string]any{"id": "c", "name": "c"}}},
				}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/code/call-chain",
		bytes.NewBufferString(`{"start_entity_id":"entity:a","end_entity_id":"entity:b","limit":2,"offset":10}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"SKIP $offset", "LIMIT $limit"} {
		if !strings.Contains(capturedCypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, capturedCypher)
		}
	}
	if capturedParams["offset"] != 10 || capturedParams["limit"] != 3 {
		t.Fatalf("params offset/limit = %v/%v, want 10/3", capturedParams["offset"], capturedParams["limit"])
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for k, want := range map[string]any{
		"count": float64(2), "limit": float64(2), "offset": float64(10),
		"truncated": true, "next_offset": float64(12),
	} {
		if got := resp[k]; got != want {
			t.Fatalf("resp[%q] = %#v, want %#v", k, got, want)
		}
	}
	if page, _ := resp["pagination"].(map[string]any); page["mode"] != "offset" || page["has_more"] != true {
		t.Fatalf("pagination = %#v", page)
	}
	for _, bad := range []string{
		`{"start_entity_id":"entity:a","end_entity_id":"entity:b","offset":-1}`,
		`{"start_entity_id":"entity:a","end_entity_id":"entity:b","offset":1001}`,
	} {
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/api/v0/code/call-chain", bytes.NewBufferString(bad)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, badRec.Code)
		}
	}
}

type fakeCallChainPaginationGraph struct {
	run func(context.Context, string, map[string]any) ([]map[string]any, error)
}

func (g *fakeCallChainPaginationGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	return g.run(ctx, cypher, params)
}

func (g *fakeCallChainPaginationGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}
