// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// callChainMountBody is the canonical call-chain request used by every mount
// test below: the payments alias resolves through the content catalog to
// repository:r_payments, and the names skip entity resolution because the
// fixture graph answers the chain read directly.
const callChainMountBody = `{"start":"wrapper","end":"helper","repo_id":"payments","max_depth":4}`

// callChainMountCatalog is the content catalog every call-chain mount leg
// shares: it resolves the payments alias the canonical body names.
func callChainMountCatalog() content.FakePortContentStore {
	return content.FakePortContentStore{
		Repositories: []querycontract.RepositoryCatalogEntry{
			{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
		},
	}
}

// callChainMountGraph answers one empty chain at depth zero, the smallest
// graph fixture that still exercises the Neo4j chain read.
func callChainMountGraph() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return []map[string]any{{"chain": []any{}, "depth": int64(0)}}, nil
		},
	}
}

// callChainMountDeps wires the canonical 200 deps for the call-chain seam:
// alias-resolving content, an answering graph reader, and the authoritative
// profile the capability gate requires.
func callChainMountDeps() CodeGraphDeps {
	return CodeGraphDeps{
		Neo4j:   callChainMountGraph(),
		Content: callChainMountCatalog(),
		Profile: ProfileLocalAuthoritative,
	}
}

// mountCallChainOnly mounts the call-chain seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountCallChainOnly(t *testing.T, deps CodeGraphDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeCallChain(mux, deps); err != nil {
		t.Fatalf("MountCodeCallChain() error = %v", err)
	}
	return mux
}

// TestMountCodeCallChainRegistersOnlyCallChain proves the seam mounts
// exactly one route: call-chain serves through it while the other three
// graph routes stay unregistered (404) on the same mux.
func TestMountCodeCallChainRegistersOnlyCallChain(t *testing.T) {
	t.Parallel()

	mux := mountCallChainOnly(t, callChainMountDeps())

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain", callChainMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("call-chain status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/call-chain/compare",
		"/api/v0/code/call-graph/metrics",
		"/api/v0/code/routes/callers",
	} {
		otherRec := serveMountedRequest(t, mux, other, callChainMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeCallChainNilMuxRegistersNothing proves a nil mux is a mount
// error, so callers cannot silently run with no route registered.
func TestMountCodeCallChainNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeCallChain(nil, callChainMountDeps()); err == nil {
		t.Fatal("MountCodeCallChain(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeCallChainEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// call-chain capability instead of failing the profile gate.
func TestMountCodeCallChainEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	deps := callChainMountDeps()
	deps.Profile = ""
	mux := mountCallChainOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain", callChainMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != "call_graph.call_chain_path" {
		t.Fatalf("truth = %#v, want call-chain capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeCallChainNonEmptyProfilePassesThrough proves the mount leaves
// a non-empty Profile alone: local_lightweight has no support for
// call-chain (authoritative-graph capability), so it must still answer 501
// through the seam.
func TestMountCodeCallChainNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	deps := callChainMountDeps()
	deps.Profile = querycontract.ProfileLocalLightweight
	mux := mountCallChainOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain", callChainMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeCallChainMatchesDirectMountByteParity proves the seam is a
// pure routing seam: for every wire shape (200 envelope on both backends,
// 200 plain, 400 validation failure, fixed-500 graph error with no backend
// leak) the seam body is byte-identical to a direct CodeHandler.Mount
// serving the same request. The nornicdb leg pins GraphBackend forwarding
// through this mount itself: call-chain renders backend-specific Cypher
// (callers.go), so a dropped backend field would serve Neo4j text on the
// seam side and break byte parity.
func TestMountCodeCallChainMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	graphErr := errors.New("call-chain parity probe: backend exploded")
	cases := []struct {
		name    string
		backend GraphBackend
		body    string
		accept  string
		graph   func() GraphQuery
		want    int
	}{
		{
			name:   "success/envelope",
			body:   callChainMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return callChainMountGraph() },
			want:   http.StatusOK,
		},
		{
			name:    "success/nornicdb",
			backend: GraphBackendNornicDB,
			body:    callChainMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			graph:   func() GraphQuery { return callChainMountGraph() },
			want:    http.StatusOK,
		},
		{
			name:  "success/plain",
			body:  callChainMountBody,
			graph: func() GraphQuery { return callChainMountGraph() },
			want:  http.StatusOK,
		},
		{
			name:   "validation/envelope",
			body:   `{"start":"wrapper","repo_id":"payments","max_depth":4}`,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return callChainMountGraph() },
			want:   http.StatusBadRequest,
		},
		{
			name:   "graph-error/envelope",
			body:   callChainMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph: func() GraphQuery {
				return fakeGraphReader{
					run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
						return nil, graphErr
					},
				}
			},
			want: http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantMux := http.NewServeMux()
			(&CodeHandler{GraphBackend: tc.backend, Neo4j: tc.graph(), Content: callChainMountCatalog(), Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/call-chain", tc.body, tc.accept)

			gotMux := mountCallChainOnly(t, CodeGraphDeps{
				GraphBackend: tc.backend,
				Neo4j:        tc.graph(),
				Content:      callChainMountCatalog(),
				Profile:      ProfileLocalAuthoritative,
			})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/call-chain", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}
			if got.Code != tc.want {
				t.Fatalf("status = %d, want %d; body = %s", got.Code, tc.want, got.Body.String())
			}
		})
	}
}

// TestMountCodeCallChainForwardsGraphAndContentReaders pins the reader
// forwarding the byte-parity legs above cannot see: dropping Content from
// the mount's CodeHandler construction breaks the payments alias the
// canonical body names (selector refusal, no 200), and the chain read goes
// through the forwarded graph reader (recorded), not around it.
func TestMountCodeCallChainForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var called bool
		mux := mountCallChainOnly(t, CodeGraphDeps{
			Neo4j: fakeGraphReader{
				run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
					called = true
					return []map[string]any{{"chain": []any{}, "depth": int64(0)}}, nil
				},
			},
			Content: callChainMountCatalog(),
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain", callChainMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !called {
			t.Fatal("graph reader not called, want the chain read through the forwarded graph reader")
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		// resolveBody names entities instead of ids, so the start/end ids
		// the graph read binds can only come from the forwarded content
		// reader. The matches mirror the entity-resolution fixture: the
		// impl (non-test) candidates win, so start resolves to
		// content-entity:start-impl.
		const resolveBody = `{"start":"handleRelationships","end":"transitiveRelationshipsGraphResponse","repo_id":"repo-1","max_depth":4}`
		resolving := resolvingContentStore{
			matches: []querycontract.EntityContent{
				{EntityID: "content-entity:test", RepoID: "repo-1", RelativePath: "go/internal/query/code_relationships_test.go", EntityType: "Function", EntityName: "handleRelationships", StartLine: 40},
				{EntityID: "content-entity:start-impl", RepoID: "repo-1", RelativePath: "go/internal/query/codequery/relationships.go", EntityType: "Function", EntityName: "handleRelationships", StartLine: 22},
				{EntityID: "content-entity:end-test", RepoID: "repo-1", RelativePath: "go/internal/query/code_call_graph_contract_test.go", EntityType: "Function", EntityName: "transitiveRelationshipsGraphResponse", StartLine: 10},
				{EntityID: "content-entity:end-impl", RepoID: "repo-1", RelativePath: "go/internal/query/codequery/relationships.go", EntityType: "Function", EntityName: "transitiveRelationshipsGraphResponse", StartLine: 250},
			},
		}
		serveWithContent := func(contentStore ContentStore) (int, map[string]any) {
			var captured map[string]any
			mux := mountCallChainOnly(t, CodeGraphDeps{
				Neo4j: fakeGraphReader{
					run: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
						captured = params
						return []map[string]any{{"chain": []any{}, "depth": int64(0)}}, nil
					},
				},
				Content: contentStore,
				Profile: ProfileLocalAuthoritative,
			})
			rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain", resolveBody, querycontract.EnvelopeMIMEType)
			return rec.Code, captured
		}

		code, captured := serveWithContent(resolving)
		if code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; captured = %#v", code, captured)
		}
		if got := captured["start_entity_id"]; got != "content-entity:start-impl" {
			t.Fatalf("start_entity_id = %#v, want the content-resolved impl id (names must resolve through the forwarded content reader)", got)
		}

		_, bareCaptured := serveWithContent(nil)
		if bareCaptured == nil {
			t.Fatal("nil-content leg never reached the graph, want the read attempted with unresolved ids")
		}
		if got := bareCaptured["start_entity_id"]; got != "" && got != nil {
			t.Fatalf("nil-content start_entity_id = %#v, want empty (no content reader, no name resolution)", got)
		}
	})
}
