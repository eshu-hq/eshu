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

// metricsMountBody is the canonical metrics request used by every mount test
// below: the granted repository passes the mandatory repo_id selector
// unscoped, and hub_functions exercises the shared edge scan.
const metricsMountBody = `{"repo_id":"repo://tenant-a/granted-service","metric_type":"hub_functions"}`

// metricsMountAliasBody is the alias variant: the payments alias resolves
// through the forwarded content catalog to repository:r_payments.
const metricsMountAliasBody = `{"repo_id":"payments","metric_type":"hub_functions"}`

// metricsMountGraph answers the edge scan with no edges, the smallest graph
// fixture that still exercises the Neo4j edge read.
func metricsMountGraph() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return nil, nil
		},
	}
}

// metricsMountDeps wires the canonical 200 deps for the metrics seam: an
// empty edge scan, no content (the route binds its grant by the mandatory
// repo_id alone), and the authoritative profile the capability gate
// requires.
func metricsMountDeps() CodeGraphDeps {
	return CodeGraphDeps{
		Neo4j:   metricsMountGraph(),
		Profile: ProfileLocalAuthoritative,
	}
}

// mountMetricsOnly mounts the metrics seam under test and fails the test on
// mount error, so each test starts from a successfully mounted mux.
func mountMetricsOnly(t *testing.T, deps CodeGraphDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeCallGraphMetrics(mux, deps); err != nil {
		t.Fatalf("MountCodeCallGraphMetrics() error = %v", err)
	}
	return mux
}

// TestMountCodeCallGraphMetricsRegistersOnlyMetrics proves the seam mounts
// exactly one route: metrics serves through it while the other three graph
// routes stay unregistered (404) on the same mux.
func TestMountCodeCallGraphMetricsRegistersOnlyMetrics(t *testing.T) {
	t.Parallel()

	mux := mountMetricsOnly(t, metricsMountDeps())

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/call-chain",
		"/api/v0/code/call-chain/compare",
		"/api/v0/code/routes/callers",
	} {
		otherRec := serveMountedRequest(t, mux, other, metricsMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeCallGraphMetricsNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeCallGraphMetricsNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeCallGraphMetrics(nil, metricsMountDeps()); err == nil {
		t.Fatal("MountCodeCallGraphMetrics(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeCallGraphMetricsEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// metrics capability instead of failing the profile gate.
func TestMountCodeCallGraphMetricsEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	deps := metricsMountDeps()
	deps.Profile = ""
	mux := mountMetricsOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != "call_graph.metrics" {
		t.Fatalf("truth = %#v, want metrics capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeCallGraphMetricsNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// metrics (authoritative-graph capability), so it must still answer 501
// through the seam.
func TestMountCodeCallGraphMetricsNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	deps := metricsMountDeps()
	deps.Profile = querycontract.ProfileLocalLightweight
	mux := mountMetricsOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeCallGraphMetricsMatchesDirectMountByteParity proves the seam
// is a pure routing seam: for every wire shape (200 envelope, 200 plain,
// 400 validation failure, fixed-500 graph error with no backend leak) the
// seam body is byte-identical to a direct CodeHandler.Mount serving the same
// request.
func TestMountCodeCallGraphMetricsMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	graphErr := errors.New("metrics parity probe: backend exploded")
	cases := []struct {
		name   string
		body   string
		accept string
		graph  func() GraphQuery
		want   int
	}{
		{
			name:   "success/envelope",
			body:   metricsMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return metricsMountGraph() },
			want:   http.StatusOK,
		},
		{
			name:  "success/plain",
			body:  metricsMountBody,
			graph: func() GraphQuery { return metricsMountGraph() },
			want:  http.StatusOK,
		},
		{
			name:   "validation/envelope",
			body:   `{"metric_type":"hub_functions"}`,
			accept: querycontract.EnvelopeMIMEType,
			graph:  func() GraphQuery { return metricsMountGraph() },
			want:   http.StatusBadRequest,
		},
		{
			name:   "graph-error/envelope",
			body:   metricsMountBody,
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
			(&CodeHandler{Neo4j: tc.graph(), Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/call-graph/metrics", tc.body, tc.accept)

			gotMux := mountMetricsOnly(t, CodeGraphDeps{
				Neo4j:   tc.graph(),
				Profile: ProfileLocalAuthoritative,
			})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/call-graph/metrics", tc.body, tc.accept)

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

// TestMountCodeCallGraphMetricsForwardsGraphAndContentReaders pins the
// reader forwarding the byte-parity legs above cannot see: the edge scan
// goes through the forwarded graph reader (recorded and droppable to 503),
// and the payments alias resolves only through the forwarded content
// catalog (nil content refuses, resolved content serves).
func TestMountCodeCallGraphMetricsForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var called bool
		mux := mountMetricsOnly(t, CodeGraphDeps{
			Neo4j: fakeGraphReader{
				run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
					called = true
					return nil, nil
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !called {
			t.Fatal("graph reader not called, want the edge scan through the forwarded graph reader")
		}
	})

	t.Run("graph-absent", func(t *testing.T) {
		t.Parallel()

		mux := mountMetricsOnly(t, CodeGraphDeps{
			Neo4j:   nil,
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountBody, querycontract.EnvelopeMIMEType)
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
		mux := mountMetricsOnly(t, CodeGraphDeps{
			Neo4j:   metricsMountGraph(),
			Content: catalog,
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/call-graph/metrics", metricsMountAliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200 (alias must resolve through the forwarded content reader); body = %s", rec.Code, rec.Body.String())
		}

		bareMux := mountMetricsOnly(t, CodeGraphDeps{
			Neo4j:   metricsMountGraph(),
			Content: nil,
			Profile: ProfileLocalAuthoritative,
		})
		bareRec := serveMountedRequest(t, bareMux, "/api/v0/code/call-graph/metrics", metricsMountAliasBody, querycontract.EnvelopeMIMEType)
		if bareRec.Code == http.StatusOK {
			t.Fatalf("nil-content status = 200, want a selector refusal (the payments alias cannot resolve without the forwarded content reader); body = %s", bareRec.Body.String())
		}
	})
}
