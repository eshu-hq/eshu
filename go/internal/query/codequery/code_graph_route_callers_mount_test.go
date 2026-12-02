// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// routeCallersMountBody is the canonical route-callers request used by every
// mount test below: the endpoint exists but has no HANDLES_ROUTE handler, so
// the route answers the 200 unsupported shape without any traversal.
const routeCallersMountBody = `{"repo_id":"repo-payments","method":"GET","path":"/dynamic"}`

// routeCallersMountGraph answers the endpoint read with one endpoint and the
// handler read with no HANDLES_ROUTE edge, the smallest graph fixture that
// still exercises the route-to-caller resolution.
func routeCallersMountGraph() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if isRouteToCallerEndpointQuery(cypher) {
				return []map[string]any{{
					"endpoint_id": "endpoint-1",
					"path":        "/dynamic",
					"repo_id":     "repo-payments",
				}}, nil
			}
			return nil, nil
		},
	}
}

// routeCallersMountDeps wires the canonical 200 deps for the route-callers
// seam: the resolving graph reader and the production profile the capability
// gate requires.
func routeCallersMountDeps() CodeGraphDeps {
	return CodeGraphDeps{
		Neo4j:   routeCallersMountGraph(),
		Profile: ProfileProduction,
	}
}

// mountRouteCallersOnly mounts the route-callers seam under test and fails
// the test on mount error, so each test starts from a successfully mounted
// mux.
func mountRouteCallersOnly(t *testing.T, deps CodeGraphDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeRouteCallers(mux, deps); err != nil {
		t.Fatalf("MountCodeRouteCallers() error = %v", err)
	}
	return mux
}

// TestMountCodeRouteCallersRegistersOnlyRouteCallers proves the seam mounts
// exactly one route: route-callers serves through it while the other three
// graph routes stay unregistered (404) on the same mux.
func TestMountCodeRouteCallersRegistersOnlyRouteCallers(t *testing.T) {
	t.Parallel()

	mux := mountRouteCallersOnly(t, routeCallersMountDeps())

	rec := serveMountedRequest(t, mux, "/api/v0/code/routes/callers", routeCallersMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("route-callers status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/call-chain",
		"/api/v0/code/call-chain/compare",
		"/api/v0/code/call-graph/metrics",
	} {
		otherRec := serveMountedRequest(t, mux, other, routeCallersMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeRouteCallersNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeRouteCallersNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeRouteCallers(nil, routeCallersMountDeps()); err == nil {
		t.Fatal("MountCodeRouteCallers(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeRouteCallersEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// route-callers capability instead of failing the profile gate.
func TestMountCodeRouteCallersEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	deps := routeCallersMountDeps()
	deps.Profile = ""
	mux := mountRouteCallersOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/routes/callers", routeCallersMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != RouteToCallerCapability {
		t.Fatalf("truth = %#v, want route-callers capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeRouteCallersNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// route-callers (authoritative-graph capability), so it must still answer
// 501 through the seam.
func TestMountCodeRouteCallersNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	deps := routeCallersMountDeps()
	deps.Profile = querycontract.ProfileLocalLightweight
	mux := mountRouteCallersOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/routes/callers", routeCallersMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeRouteCallersMatchesDirectMountByteParity proves the seam is a
// pure routing seam: for every wire shape (200 envelope, 200 plain, 400
// validation failure, fixed-500 graph error with no backend leak) the seam
// body is byte-identical to a direct CodeHandler.Mount serving the same
// request.
func TestMountCodeRouteCallersMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	graphErr := errors.New("route-callers parity probe: backend exploded")
	cases := []struct {
		name   string
		body   string
		accept string
		graph  func() GraphQuery
		want   int
	}{
		{
			name:   "success/envelope",
			body:   routeCallersMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return routeCallersMountGraph() },
			want:   http.StatusOK,
		},
		{
			name:  "success/plain",
			body:  routeCallersMountBody,
			graph: func() GraphQuery { return routeCallersMountGraph() },
			want:  http.StatusOK,
		},
		{
			name:   "validation/envelope",
			body:   `{"repo_id":"repo-payments","method":"GET"}`,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return routeCallersMountGraph() },
			want:   http.StatusBadRequest,
		},
		{
			name:   "graph-error/envelope",
			body:   routeCallersMountBody,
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
			(&CodeHandler{Neo4j: tc.graph(), Profile: ProfileProduction}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/routes/callers", tc.body, tc.accept)

			gotMux := mountRouteCallersOnly(t, CodeGraphDeps{
				Neo4j:   tc.graph(),
				Profile: ProfileProduction,
			})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/routes/callers", tc.body, tc.accept)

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

// TestMountCodeRouteCallersForwardsGraphReader pins the reader forwarding
// the byte-parity legs above cannot see: the endpoint resolution goes
// through the forwarded graph reader (recorded), and dropping it turns the
// 200 into the staying fail-closed 503 instead of an empty answer.
func TestMountCodeRouteCallersForwardsGraphReader(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var seenEndpoint bool
		mux := mountRouteCallersOnly(t, CodeGraphDeps{
			Neo4j: fakeGraphReader{
				run: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					if isRouteToCallerEndpointQuery(cypher) {
						seenEndpoint = true
						return []map[string]any{{
							"endpoint_id": "endpoint-1",
							"path":        "/dynamic",
							"repo_id":     "repo-payments",
						}}, nil
					}
					return nil, nil
				},
			},
			Profile: ProfileProduction,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/routes/callers", routeCallersMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !seenEndpoint {
			t.Fatal("endpoint query not seen, want the resolution through the forwarded graph reader")
		}
	})

	t.Run("graph-absent", func(t *testing.T) {
		t.Parallel()

		mux := mountRouteCallersOnly(t, CodeGraphDeps{
			Neo4j:   nil,
			Profile: ProfileProduction,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/routes/callers", routeCallersMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil-graph status = %d, want 503; body = %s", rec.Code, rec.Body.String())
		}
	})
}
