// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Cypher/visualize mount seam tests (eshu-hq/eshu-api#376 and #398):
// CodeCypherDeps plus MountCodeCypher and MountCodeVisualize must be pure
// routing seams over the shared CodeHandler, one route each. The read-only
// Cypher gate (mutation-keyword rejection) lives in the handlers and is
// pinned here by byte parity with the direct mount, never reimplemented.

const (
	// cypherMountBody is the canonical read-only query used by every cypher
	// seam test below: it serves 200 through the direct handler.
	cypherMountBody = `{"cypher_query": "MATCH (n) RETURN count(n) AS count"}`
	// cypherMutationBody carries a mutation keyword the handler must reject
	// with 400 before any graph read.
	cypherMutationBody = `{"cypher_query": "CREATE (n:Node) RETURN n"}`
	// visualizeMountBody is the canonical read-only query used by every
	// visualize seam test below: it serves 200 through the direct handler.
	visualizeMountBody = `{"cypher_query": "MATCH (n:Service) RETURN n LIMIT 10"}`
	// visualizeMutationBody carries a mutation keyword the visualize handler
	// must reject with 400 before any graph read.
	visualizeMutationBody = `{"cypher_query": "MATCH (n) DELETE n"}`
)

// mountCypherOnly mounts the cypher seam under test and fails the test on
// mount error, so each test starts from a successfully mounted mux.
func mountCypherOnly(t *testing.T, deps CodeCypherDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeCypher(mux, deps); err != nil {
		t.Fatalf("MountCodeCypher() error = %v", err)
	}
	return mux
}

// mountVisualizeOnly mounts the visualize seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountVisualizeOnly(t *testing.T, deps CodeCypherDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeVisualize(mux, deps); err != nil {
		t.Fatalf("MountCodeVisualize() error = %v", err)
	}
	return mux
}

// decodeCypherMountEnvelope decodes one envelope-accept response from a
// mounted seam test.
func decodeCypherMountEnvelope(t *testing.T, rec *httptest.ResponseRecorder) ResponseEnvelope {
	t.Helper()
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; body = %s", err, rec.Body.String())
	}
	return env
}

// cypherSuccessRows is the canned graph read both parity sides serve for
// the 200 legs: one scalar row, no graph types needed.
func cypherSuccessRows() []map[string]any {
	return []map[string]any{{"count": 42}}
}

// TestMountCodeCypherRegistersOnlyCypher proves the cypher seam mounts
// exactly one route: cypher serves through it while the visualize route and
// other code routes stay unregistered (404) on the same mux.
func TestMountCodeCypherRegistersOnlyCypher(t *testing.T) {
	t.Parallel()

	mux := mountCypherOnly(t, CodeCypherDeps{
		Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return cypherSuccessRows(), nil
		}},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/cypher", cypherMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("cypher status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/visualize",
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/relationships",
	} {
		otherRec := serveMountedRequest(t, mux, other, cypherMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeVisualizeRegistersOnlyVisualize proves the visualize seam
// mounts exactly one route: visualize serves through it while the cypher
// route and other code routes stay unregistered (404) on the same mux.
func TestMountCodeVisualizeRegistersOnlyVisualize(t *testing.T) {
	t.Parallel()

	mux := mountVisualizeOnly(t, CodeCypherDeps{
		Neo4j:   fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, nil }},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/visualize", visualizeMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("visualize status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/cypher",
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/relationships",
	} {
		otherRec := serveMountedRequest(t, mux, other, visualizeMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeCypherNilMuxRegistersNothing proves a nil mux is a mount
// error for both seams, so callers cannot silently run with no route
// registered.
func TestMountCodeCypherNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	deps := CodeCypherDeps{Neo4j: &stubGraphReader{}, Profile: ProfileLocalAuthoritative}
	if err := MountCodeCypher(nil, deps); err == nil {
		t.Error("MountCodeCypher(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeVisualize(nil, deps); err == nil {
		t.Error("MountCodeVisualize(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeCypherEmptyProfileServes200Not501 proves the cypher mount
// defaults an empty Profile to production: the request serves 200 with the
// read-only-cypher capability instead of failing the profile gate.
func TestMountCodeCypherEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountCypherOnly(t, CodeCypherDeps{
		Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return cypherSuccessRows(), nil
		}},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/cypher", cypherMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCypherMountEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != readOnlyCypherCapability {
		t.Fatalf("truth = %#v, want read-only-cypher capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeVisualizeEmptyProfileServes200Not501 proves the visualize
// mount defaults an empty Profile to production: the request serves 200
// with the visualization capability instead of failing the profile gate.
func TestMountCodeVisualizeEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountVisualizeOnly(t, CodeCypherDeps{
		Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, nil }},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/visualize", visualizeMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCypherMountEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != visualizationGraphQueryCapability {
		t.Fatalf("truth = %#v, want visualization capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeCypherNonEmptyProfilePassesThrough proves the cypher mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// read-only cypher (capability matrix: unsupported), so it must still answer
// 501 through the seam, byte-identical to the direct mount.
func TestMountCodeCypherNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	direct := http.NewServeMux()
	(&CodeHandler{Neo4j: &stubGraphReader{}, Profile: querycontract.ProfileLocalLightweight}).Mount(direct)
	want := serveMountedRequest(t, direct, "/api/v0/code/cypher", cypherMountBody, querycontract.EnvelopeMIMEType)

	mux := mountCypherOnly(t, CodeCypherDeps{Neo4j: &stubGraphReader{}, Profile: querycontract.ProfileLocalLightweight})
	got := serveMountedRequest(t, mux, "/api/v0/code/cypher", cypherMountBody, querycontract.EnvelopeMIMEType)

	if got.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", got.Code, got.Body.String())
	}
	if got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Errorf("lightweight differs from direct: status %d vs %d; seam body = %s", got.Code, want.Code, got.Body.String())
	}
}

// TestMountCodeVisualizeNonEmptyProfilePassesThrough proves the visualize
// mount leaves a non-empty Profile alone: local_lightweight has no support
// for graph-query visualization, so it must still answer 501 through the
// seam, byte-identical to the direct mount.
func TestMountCodeVisualizeNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	direct := http.NewServeMux()
	(&CodeHandler{Neo4j: &stubGraphReader{}, Profile: querycontract.ProfileLocalLightweight}).Mount(direct)
	want := serveMountedRequest(t, direct, "/api/v0/code/visualize", visualizeMountBody, querycontract.EnvelopeMIMEType)

	mux := mountVisualizeOnly(t, CodeCypherDeps{Neo4j: &stubGraphReader{}, Profile: querycontract.ProfileLocalLightweight})
	got := serveMountedRequest(t, mux, "/api/v0/code/visualize", visualizeMountBody, querycontract.EnvelopeMIMEType)

	if got.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", got.Code, got.Body.String())
	}
	if got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Errorf("lightweight differs from direct: status %d vs %d; seam body = %s", got.Code, want.Code, got.Body.String())
	}
}

// cypherParityCase is one byte-parity comparison between a cypher-family
// seam mount and a direct CodeHandler.Mount serving the same request.
type cypherParityCase struct {
	name       string
	route      string
	mount      func(*http.ServeMux, CodeCypherDeps) error
	body       string
	accept     string
	run        func(context.Context, string, map[string]any) ([]map[string]any, error)
	wantCalls  int
	wantStatus int
}

// runCypherParity proves one seam is a pure routing seam for every wire
// shape: the seam body is byte-identical to a direct CodeHandler.Mount
// serving the same request, at the same status.
func runCypherParity(t *testing.T, cases []cypherParityCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotCalls int
			wantRun := tc.run
			gotRun := tc.run
			if tc.wantCalls > 0 {
				orig := tc.run
				gotRun = func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
					gotCalls++
					return orig(ctx, cypher, params)
				}
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: fakeGraphReader{run: wantRun}, Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, tc.route, tc.body, tc.accept)

			gotMux := http.NewServeMux()
			if err := tc.mount(gotMux, CodeCypherDeps{Neo4j: fakeGraphReader{run: gotRun}, Profile: ProfileLocalAuthoritative}); err != nil {
				t.Fatalf("mount error = %v", err)
			}
			got := serveMountedRequest(t, gotMux, tc.route, tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}
			if got.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", got.Code, tc.wantStatus, got.Body.String())
			}
			if tc.wantCalls > 0 && gotCalls != tc.wantCalls {
				t.Errorf("seam graph calls = %d, want %d (mount must forward the Neo4j reader)", gotCalls, tc.wantCalls)
			}
		})
	}
}

// TestMountCodeCypherMatchesDirectMountByteParity proves the cypher seam is
// a pure routing seam: for every wire shape (200 envelope, 200 plain,
// mutation-keyword 400 rejection with no graph call, fixed-500 store error
// with no backend leak, empty-query 400) the seam body is byte-identical to
// a direct CodeHandler.Mount serving the same request. The mutation leg pins
// the read-only gate: the seam rejects exactly as the direct handler does
// because the handler owns the gate.
func TestMountCodeCypherMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("cypher parity probe: backend exploded")
	success := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return cypherSuccessRows(), nil
	}
	failing := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return nil, storeErr
	}
	mount := func(m *http.ServeMux, d CodeCypherDeps) error { return MountCodeCypher(m, d) }

	runCypherParity(t, []cypherParityCase{
		{
			name: "success/envelope", route: "/api/v0/code/cypher", mount: mount,
			body: cypherMountBody, accept: querycontract.EnvelopeMIMEType, run: success, wantCalls: 1, wantStatus: http.StatusOK,
		},
		{
			name: "success/plain", route: "/api/v0/code/cypher", mount: mount,
			body: cypherMountBody, run: success, wantCalls: 1, wantStatus: http.StatusOK,
		},
		{
			name: "mutation-rejection/envelope", route: "/api/v0/code/cypher", mount: mount,
			body: cypherMutationBody, accept: querycontract.EnvelopeMIMEType,
			run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
				t.Error("graph reader called for a mutation query, want rejection before the read")
				return nil, nil
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "store-error/envelope", route: "/api/v0/code/cypher", mount: mount,
			body: cypherMountBody, accept: querycontract.EnvelopeMIMEType, run: failing, wantCalls: 1, wantStatus: http.StatusInternalServerError,
		},
		{
			name: "empty-query/envelope", route: "/api/v0/code/cypher", mount: mount,
			body: `{}`, accept: querycontract.EnvelopeMIMEType, run: success, wantStatus: http.StatusBadRequest,
		},
	})

	// The store-error leg must carry the fixed failure message without the
	// backend text: re-serve it once for the content assertion parity cannot
	// make.
	mux := mountCypherOnly(t, CodeCypherDeps{
		Neo4j:   fakeGraphReader{run: failing},
		Profile: ProfileLocalAuthoritative,
	})
	rec := serveMountedRequest(t, mux, "/api/v0/code/cypher", cypherMountBody, querycontract.EnvelopeMIMEType)
	if !strings.Contains(rec.Body.String(), readOnlyCypherFailedMessage) {
		t.Errorf("body = %s, want the fixed %q", rec.Body.String(), readOnlyCypherFailedMessage)
	}
	if strings.Contains(rec.Body.String(), "backend exploded") {
		t.Errorf("body leaks the backend error: %s", rec.Body.String())
	}
}

// TestMountCodeVisualizeMatchesDirectMountByteParity proves the visualize
// seam is a pure routing seam: for every wire shape (200 envelope, 200
// plain, mutation-keyword 400 rejection with no graph call, fixed-500 store
// error with no backend leak, empty-query 400) the seam body is
// byte-identical to a direct CodeHandler.Mount serving the same request.
// The mutation leg pins the read-only gate: the seam rejects exactly as the
// direct handler does because the handler owns the gate.
func TestMountCodeVisualizeMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("visualize parity probe: backend exploded")
	success := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return nil, nil
	}
	failing := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return nil, storeErr
	}
	mount := func(m *http.ServeMux, d CodeCypherDeps) error { return MountCodeVisualize(m, d) }

	runCypherParity(t, []cypherParityCase{
		{
			name: "success/envelope", route: "/api/v0/code/visualize", mount: mount,
			body: visualizeMountBody, accept: querycontract.EnvelopeMIMEType, run: success, wantCalls: 1, wantStatus: http.StatusOK,
		},
		{
			name: "success/plain", route: "/api/v0/code/visualize", mount: mount,
			body: visualizeMountBody, run: success, wantCalls: 1, wantStatus: http.StatusOK,
		},
		{
			name: "mutation-rejection/envelope", route: "/api/v0/code/visualize", mount: mount,
			body: visualizeMutationBody, accept: querycontract.EnvelopeMIMEType,
			run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
				t.Error("graph reader called for a mutation query, want rejection before the read")
				return nil, nil
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "store-error/envelope", route: "/api/v0/code/visualize", mount: mount,
			body: visualizeMountBody, accept: querycontract.EnvelopeMIMEType, run: failing, wantCalls: 1, wantStatus: http.StatusInternalServerError,
		},
		{
			name: "empty-query/envelope", route: "/api/v0/code/visualize", mount: mount,
			body: `{}`, accept: querycontract.EnvelopeMIMEType, run: success, wantStatus: http.StatusBadRequest,
		},
	})

	// The store-error leg must carry the fixed failure message without the
	// backend text: re-serve it once for the content assertion parity cannot
	// make.
	mux := mountVisualizeOnly(t, CodeCypherDeps{
		Neo4j:   fakeGraphReader{run: failing},
		Profile: ProfileLocalAuthoritative,
	})
	rec := serveMountedRequest(t, mux, "/api/v0/code/visualize", visualizeMountBody, querycontract.EnvelopeMIMEType)
	if !strings.Contains(rec.Body.String(), visualizationQueryFailedMessage) {
		t.Errorf("body = %s, want the fixed %q", rec.Body.String(), visualizationQueryFailedMessage)
	}
	if strings.Contains(rec.Body.String(), "backend exploded") {
		t.Errorf("body leaks the backend error: %s", rec.Body.String())
	}
}
