// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// compareMountBody is the canonical compare request used by every mount test
// below: the diamond fixture answers a-e with four shortest-first paths.
const compareMountBody = `{"repo_id":"repo-x","start_entity_id":"a","end_entity_id":"e","max_depth":4,"max_paths":5}`

// compareMountAliasBody is the alias variant: the payments alias resolves
// through the forwarded content catalog, so the diamond read still serves.
const compareMountAliasBody = `{"repo_id":"payments","start_entity_id":"a","end_entity_id":"e","max_depth":4,"max_paths":5}`

// compareMountDeps wires the canonical 200 deps for the compare seam: the
// diamond graph reader, an (unused-for-ids) content store, and the
// authoritative profile the capability gate requires.
func compareMountDeps() CodeGraphDeps {
	return CodeGraphDeps{
		Neo4j:   fakeGraphReader{run: diamondCompareGraph().run},
		Content: content.FakePortContentStore{},
		Profile: ProfileLocalAuthoritative,
	}
}

// mountCompareOnly mounts the compare seam under test and fails the test on
// mount error, so each test starts from a successfully mounted mux.
func mountCompareOnly(t *testing.T, deps CodeGraphDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeCallChainCompare(mux, deps); err != nil {
		t.Fatalf("MountCodeCallChainCompare() error = %v", err)
	}
	return mux
}

// TestMountCodeCallChainCompareRegistersOnlyCompare proves the seam mounts
// exactly one route: compare serves through it while the other three graph
// routes stay unregistered (404) on the same mux.
func TestMountCodeCallChainCompareRegistersOnlyCompare(t *testing.T) {
	t.Parallel()

	mux := mountCompareOnly(t, compareMountDeps())

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("compare status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/call-chain",
		"/api/v0/code/call-graph/metrics",
		"/api/v0/code/routes/callers",
	} {
		otherRec := serveMountedRequest(t, mux, other, compareMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeCallChainCompareNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeCallChainCompareNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeCallChainCompare(nil, compareMountDeps()); err == nil {
		t.Fatal("MountCodeCallChainCompare(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeCallChainCompareEmptyProfileDefaultsToProduction proves the
// mount defaults an empty Profile to production: compare requires
// local_authoritative (CompareCodePathsCapability has no production truth
// ceiling), so the defaulted request answers 501 — and the 501 names
// production as the current profile, proving the mount defaulted instead of
// passing "" through to the handler's own normalization.
func TestMountCodeCallChainCompareEmptyProfileDefaultsToProduction(t *testing.T) {
	t.Parallel()

	deps := compareMountDeps()
	deps.Profile = ""
	mux := mountCompareOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("empty-profile status = %d, want 501 (compare requires local_authoritative, not the defaulted production); body = %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"current":"production"`) {
		t.Fatalf("501 body = %s, want profiles.current production (empty deps profile must default to production)", body)
	}
}

// TestMountCodeCallChainCompareNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// compare (authoritative-graph capability), so it must still answer 501
// through the seam.
func TestMountCodeCallChainCompareNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	deps := compareMountDeps()
	deps.Profile = querycontract.ProfileLocalLightweight
	mux := mountCompareOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeCallChainCompareMatchesDirectMountByteParity proves the seam
// is a pure routing seam: for every wire shape (200 envelope on both
// backends, 200 plain, 400 validation failure, fixed-500 graph error with no
// backend leak) the seam body is byte-identical to a direct
// CodeHandler.Mount serving the same request. The nornicdb leg pins
// GraphBackend forwarding: the same request renders backend-specific Cypher
// on both sides.
func TestMountCodeCallChainCompareMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	graphErr := errors.New("compare parity probe: backend exploded")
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
			body:   compareMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return fakeGraphReader{run: diamondCompareGraph().run} },
			want:   http.StatusOK,
		},
		{
			name:    "success/nornicdb",
			backend: GraphBackendNornicDB,
			body:    compareMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			graph:   func() GraphQuery { return fakeGraphReader{run: diamondCompareGraph().run} },
			want:    http.StatusOK,
		},
		{
			name:  "success/plain",
			body:  compareMountBody,
			graph: func() GraphQuery { return fakeGraphReader{run: diamondCompareGraph().run} },
			want:  http.StatusOK,
		},
		{
			name:   "validation/envelope",
			body:   `{"repo_id":"repo-x","start_entity_id":"a","end_entity_id":"e","cross_repo":true}`,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return fakeGraphReader{run: diamondCompareGraph().run} },
			want:   http.StatusBadRequest,
		},
		{
			name:   "graph-error/envelope",
			body:   compareMountBody,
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
			(&CodeHandler{GraphBackend: tc.backend, Neo4j: tc.graph(), Content: content.FakePortContentStore{}, Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/call-chain/compare", tc.body, tc.accept)

			gotMux := mountCompareOnly(t, CodeGraphDeps{
				GraphBackend: tc.backend,
				Neo4j:        tc.graph(),
				Content:      content.FakePortContentStore{},
				Profile:      ProfileLocalAuthoritative,
			})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/call-chain/compare", tc.body, tc.accept)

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

// TestMountCodeCallChainCompareForwardsGraphAndContentReaders pins the
// reader forwarding the byte-parity legs above cannot see: the BFS hops go
// through the forwarded graph reader (recorded and droppable to 503), and
// the payments alias resolves only through the forwarded content catalog
// (nil content refuses, resolved content serves).
func TestMountCodeCallChainCompareForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var called bool
		diamond := diamondCompareGraph()
		mux := mountCompareOnly(t, CodeGraphDeps{
			Neo4j: fakeGraphReader{run: func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				called = true
				return diamond.run(ctx, cypher, params)
			}},
			Content: content.FakePortContentStore{},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !called {
			t.Fatal("graph reader not called, want the BFS hops through the forwarded graph reader")
		}
	})

	t.Run("graph-absent", func(t *testing.T) {
		t.Parallel()

		mux := mountCompareOnly(t, CodeGraphDeps{
			Neo4j:   nil,
			Content: content.FakePortContentStore{},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code == http.StatusOK {
			t.Fatalf("nil-graph status = 200, want a graph-unavailable refusal; body = %s", rec.Body.String())
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		catalog := content.FakePortContentStore{
			Repositories: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
			},
		}
		mux := mountCompareOnly(t, CodeGraphDeps{
			Neo4j:   fakeGraphReader{run: diamondCompareGraph().run},
			Content: catalog,
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-chain/compare", compareMountAliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200 (alias must resolve through the forwarded content reader); body = %s", rec.Code, rec.Body.String())
		}

		bareMux := mountCompareOnly(t, CodeGraphDeps{
			Neo4j:   fakeGraphReader{run: diamondCompareGraph().run},
			Content: nil,
			Profile: ProfileLocalAuthoritative,
		})
		bareRec := serveMountedRequest(t, bareMux, "/api/v0/code/call-chain/compare", compareMountAliasBody, querycontract.EnvelopeMIMEType)
		if bareRec.Code == http.StatusOK {
			t.Fatalf("nil-content status = 200, want a selector refusal (the payments alias cannot resolve without the forwarded content reader); body = %s", bareRec.Body.String())
		}
	})
}
