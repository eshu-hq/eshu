// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Search mount seam tests (eshu-hq/eshu-api#393 and #396): CodeSearchDeps
// plus MountCodeSearch and MountCodeSymbolSearch are pure routing seams.

const searchMountBody = `{"query":"Handle","repo_id":"repo-a","language":"go","limit":5}`

const symbolSearchMountBody = `{"symbol":"renderApp","repo_id":"repo-a"}`

// searchMountEntities answers "Handle" (content search) and "renderApp"
// (symbol lookup) through the plain FakePortContentStore reads.

// rerankParityEntities is the two-row payment fixture the hybrid ranker
// provably reorders (weak lexical token vs dense query terms).
var rerankParityEntities = []EntityContent{
	{RepoID: "repo-a", EntityID: "entity-weak", EntityName: "processOrderTotals", EntityType: "function", RelativePath: "billing/totals.go", Language: "go", SourceCache: "func processOrderTotals() { return sum(prices) }"},
	{RepoID: "repo-a", EntityID: "entity-strong", EntityName: "processPaymentRefund", EntityType: "function", RelativePath: "payments/refund.go", Language: "go", SourceCache: "process payment refund: validate payment, process refund, emit payment refund event"},
}

func searchMountEntities() []EntityContent {
	return []EntityContent{
		{RepoID: "repo-a", EntityID: "entity-handle", EntityName: "HandleOrder", EntityType: "function", RelativePath: "orders/handle.go", Language: "go", SourceCache: "func HandleOrder() { handle the order }"},
		{RepoID: "repo-a", EntityID: "entity-render", EntityName: "renderApp", EntityType: "function", RelativePath: "ui/render.go", Language: "go", SourceCache: "func renderApp() { render the app }"},
	}
}

// emptySearchGraphReader answers no graph matches (content/name fallback).
func emptySearchGraphReader() fakeGraphReader {
	return fakeGraphReader{
		run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return nil, nil
		},
	}
}

// mountSearchOnly mounts the search seam or fails the test.
func mountSearchOnly(t *testing.T, deps CodeSearchDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeSearch(mux, deps); err != nil {
		t.Fatalf("MountCodeSearch() error = %v", err)
	}
	return mux
}

// mountSymbolSearchOnly mounts the symbol seam or fails the test.
func mountSymbolSearchOnly(t *testing.T, deps CodeSearchDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeSymbolSearch(mux, deps); err != nil {
		t.Fatalf("MountCodeSymbolSearch() error = %v", err)
	}
	return mux
}

// serveMountedSearchRequest serves one scoped POST through mux (Accept set
// only when accept is non-empty; the repo-a grant runs the content reads).
func serveMountedSearchRequest(t *testing.T, mux *http.ServeMux, path, body, accept string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	}))
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// searchMountData decodes the data object of a seam JSON response (the
// WriteSuccess envelope nests the payload under "data").
func searchMountData(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; body = %s", err, rec.Body.String())
	}
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %s, want the response payload object", rec.Body.String())
	}
	return data
}

// TestMountCodeSearchRegistersOnlySearch proves the seam mounts exactly one
// route (search serves; symbols/search stays 404).
func TestMountCodeSearchRegistersOnlySearch(t *testing.T) {
	t.Parallel()

	mux := mountSearchOnly(t, CodeSearchDeps{
		Neo4j:   emptySearchGraphReader(),
		Content: content.FakePortContentStore{Entities: searchMountEntities()},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedSearchRequest(t, mux, "/api/v0/code/search", searchMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	other := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
	if other.Code != http.StatusNotFound {
		t.Errorf("symbols/search status = %d, want 404 (seam must not register it); body = %s", other.Code, other.Body.String())
	}
}

// TestMountCodeSymbolSearchRegistersOnlySymbolSearch proves the symbol seam
// mounts exactly one route (symbols/search serves; search stays 404).
func TestMountCodeSymbolSearchRegistersOnlySymbolSearch(t *testing.T) {
	t.Parallel()

	mux := mountSymbolSearchOnly(t, CodeSearchDeps{
		Neo4j:   emptySearchGraphReader(),
		Content: content.FakePortContentStore{Entities: searchMountEntities()},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("symbols/search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	other := serveMountedSearchRequest(t, mux, "/api/v0/code/search", searchMountBody, querycontract.EnvelopeMIMEType)
	if other.Code != http.StatusNotFound {
		t.Errorf("search status = %d, want 404 (seam must not register it); body = %s", other.Code, other.Body.String())
	}
}

// TestMountCodeSearchNilMuxRegistersNothing proves a nil mux is a mount
// error, so callers cannot silently run with no route registered.
func TestMountCodeSearchNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeSearch(nil, CodeSearchDeps{Profile: ProfileLocalAuthoritative}); err == nil {
		t.Fatal("MountCodeSearch(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeSymbolSearchNilMuxRegistersNothing proves the same fail-closed
// contract for the symbol seam.
func TestMountCodeSymbolSearchNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	if err := MountCodeSymbolSearch(nil, CodeSearchDeps{Profile: ProfileLocalAuthoritative}); err == nil {
		t.Fatal("MountCodeSymbolSearch(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeSearchEmptyProfileServes200Not501 proves the mount defaults
// an empty Profile to production (serves 200).
func TestMountCodeSearchEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountSearchOnly(t, CodeSearchDeps{
		Neo4j:   emptySearchGraphReader(),
		Content: content.FakePortContentStore{Entities: searchMountEntities()},
	})

	rec := serveMountedSearchRequest(t, mux, "/api/v0/code/search", searchMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeSymbolSearchEmptyProfileServes200Not501 proves the same for
// the symbol seam.
func TestMountCodeSymbolSearchEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountSymbolSearchOnly(t, CodeSearchDeps{
		Neo4j:   emptySearchGraphReader(),
		Content: content.FakePortContentStore{Entities: searchMountEntities()},
	})

	rec := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMountCodeSymbolSearchNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: no profile gates a 501 here, so the
// truth envelope must echo the mounted profile, not production.
func TestMountCodeSymbolSearchNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountSymbolSearchOnly(t, CodeSearchDeps{
		Neo4j:   emptySearchGraphReader(),
		Content: content.FakePortContentStore{Entities: searchMountEntities()},
		Profile: querycontract.ProfileLocalLightweight,
	})

	rec := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("lightweight status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"profile":"local_lightweight"`) {
		t.Errorf("body = %s, want the truth envelope to echo the mounted profile, not production", body)
	}
}

// errSearchContentStore injects a fixed content-read failure.
type errSearchContentStore struct {
	content.FakePortContentStore
	err error
}

func (s *errSearchContentStore) SearchCodeCandidates(context.Context, string, string, string, int, bool) ([]EntityContent, []EntityContent, error) {
	return nil, nil, s.err
}

// searchParityDeps builds independent doubles for the direct and seam sides.
func searchParityDeps(store func() ContentStore, ranker func() codemodel.CodeResultReranker) (CodeSearchDeps, *CodeHandler) {
	var deps ContentStore
	var direct ContentStore
	if store != nil {
		deps = store()
		direct = store()
	}
	var depsRanker, directRanker codemodel.CodeResultReranker
	if ranker != nil {
		depsRanker = ranker()
		directRanker = ranker()
	}
	return CodeSearchDeps{Neo4j: emptySearchGraphReader(), Content: deps, Profile: ProfileLocalAuthoritative, HybridRanker: depsRanker},
		&CodeHandler{Neo4j: emptySearchGraphReader(), Content: direct, Profile: ProfileLocalAuthoritative, HybridRanker: directRanker}
}

// TestMountCodeSearchMatchesDirectMountByteParity proves the seam is byte-
// identical to a direct mount on every wire shape. The ranker leg would
// diverge if the mount dropped HybridRanker; it pins the hybrid mark too.
func TestMountCodeSearchMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("search parity probe: content exploded")
	cases := []struct {
		name   string
		body   string
		accept string
		store  func() ContentStore
		ranker func() codemodel.CodeResultReranker
	}{
		{name: "success/envelope/nil-ranker", body: searchMountBody, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} }},
		{name: "success/plain/nil-ranker", body: searchMountBody,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} }},
		{name: "success/envelope/reranked", body: `{"query":"payment refund","repo_id":"repo-a","limit":5}`, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore {
				return &recordingCodeSearchContentStore{byRepo: map[string][]EntityContent{"repo-a": rerankParityEntities}}
			},
			ranker: func() codemodel.CodeResultReranker { return codemodel.NewCodeHybridRanker(true) }},
		{name: "store-error/envelope", body: searchMountBody, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return &errSearchContentStore{err: storeErr} }},
		{name: "bad-query/envelope", body: `{"query":"","repo_id":"repo-a"}`, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			deps, direct := searchParityDeps(tc.store, tc.ranker)

			wantMux := http.NewServeMux()
			direct.Mount(wantMux)
			want := serveMountedSearchRequest(t, wantMux, "/api/v0/code/search", tc.body, tc.accept)

			got := serveMountedSearchRequest(t, mountSearchOnly(t, deps), "/api/v0/code/search", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope/nil-ranker", "success/envelope/reranked":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				results, ok := searchMountData(t, got)["results"].([]any)
				if !ok || len(results) == 0 {
					t.Fatalf("results = %s, want the Handle content rows", got.Body.String())
				}
				if tc.ranker != nil {
					first, _ := results[0].(map[string]any)
					if first["entity_id"] != "entity-strong" {
						t.Errorf("top result entity_id = %v, want entity-strong (mount must thread HybridRanker)", first["entity_id"])
					}
					if first["search_backend"] != "hybrid" {
						t.Errorf("top result search_backend = %v, want hybrid (mount must thread HybridRanker)", first["search_backend"])
					}
				}
			case "success/plain/nil-ranker":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
			case "bad-query/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}

// TestMountCodeSymbolSearchMatchesDirectMountByteParity proves the symbol
// seam is byte-identical to the direct mount on every wire shape.
func TestMountCodeSymbolSearchMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		body    string
		accept  string
		store   func() ContentStore
		wantNil bool
	}{
		{name: "success/envelope", body: symbolSearchMountBody, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} }},
		{name: "missing-symbol/envelope", body: `{"repo_id":"repo-a"}`, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} }},
		{name: "nil-store/envelope", body: symbolSearchMountBody, accept: querycontract.EnvelopeMIMEType, wantNil: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantStore, gotStore ContentStore
			var wantGraph, gotGraph GraphQuery
			if !tc.wantNil {
				wantStore = tc.store()
				gotStore = tc.store()
				wantGraph = emptySearchGraphReader()
				gotGraph = emptySearchGraphReader()
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantGraph, Content: wantStore, Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedSearchRequest(t, wantMux, "/api/v0/code/symbols/search", tc.body, tc.accept)

			gotMux := mountSymbolSearchOnly(t, CodeSearchDeps{Neo4j: gotGraph, Content: gotStore, Profile: ProfileLocalAuthoritative})
			got := serveMountedSearchRequest(t, gotMux, "/api/v0/code/symbols/search", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if body := searchMountData(t, got); body["source_backend"] != symbolSourceBackendNameFallback {
					t.Errorf("source_backend = %v, want %q (plain fake answers the name fallback)", body["source_backend"], symbolSourceBackendNameFallback)
				}
			case "missing-symbol/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}

// TestMountCodeSearchForwardsGraphAndContentReaders pins the forwarding the
// parity legs cannot see (they wire an empty graph reader on both sides).
func TestMountCodeSearchForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		mux := mountSearchOnly(t, CodeSearchDeps{
			Neo4j: fakeGraphReader{
				run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					return []map[string]any{{"entity_id": "entity-graph", "name": "HandleOrder", "repo_id": "repo-a", "repo_name": "repo-a", "file_path": "orders/handle.go", "language": "go", "start_line": 1, "end_line": 10}}, nil
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedSearchRequest(t, mux, "/api/v0/code/search", searchMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if body := searchMountData(t, rec); body["source"] != "graph" {
			t.Errorf("source = %v, want graph (row must come through the forwarded graph reader)", body["source"])
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		mux := mountSearchOnly(t, CodeSearchDeps{
			Neo4j:   emptySearchGraphReader(),
			Content: content.FakePortContentStore{Entities: searchMountEntities()},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedSearchRequest(t, mux, "/api/v0/code/search", searchMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		results, ok := searchMountData(t, rec)["results"].([]any)
		if !ok || len(results) == 0 {
			t.Fatalf("results = %s, want the Handle content rows", rec.Body.String())
		}
		first, _ := results[0].(map[string]any)
		if id, _ := first["entity_id"].(string); !strings.Contains(id, "entity-handle") {
			t.Errorf("top entity_id = %v, want the content fixture row (mount must forward Content)", first["entity_id"])
		}
	})
}

// TestMountCodeSymbolSearchForwardsGraphAndContentReaders pins the symbol
// seam's reader forwarding (content leg via name fallback, graph leg via
// the graph path).
func TestMountCodeSymbolSearchForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		mux := mountSymbolSearchOnly(t, CodeSearchDeps{
			Content: content.FakePortContentStore{Entities: searchMountEntities()},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if body := searchMountData(t, rec); body["source_backend"] != symbolSourceBackendNameFallback {
			t.Errorf("source_backend = %v, want %q (row must come through the forwarded content reader)", body["source_backend"], symbolSourceBackendNameFallback)
		}
	})

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		mux := mountSymbolSearchOnly(t, CodeSearchDeps{
			Neo4j: fakeGraphReader{
				run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					return []map[string]any{{"entity_id": "entity-graph", "name": "renderApp", "repo_id": "repo-a", "file_path": "ui/render.go", "start_line": 1, "end_line": 10}}, nil
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedSearchRequest(t, mux, "/api/v0/code/symbols/search", symbolSearchMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if body := searchMountData(t, rec); body["source_backend"] != "graph" {
			t.Errorf("source_backend = %v, want graph (row must come through the forwarded graph reader)", body["source_backend"])
		}
	})
}
