// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// codeownersCrossTenantRepo is the ungranted repository whose ownership and
// manifest owner must never leak to a scoped caller granted only repo-a.
const codeownersCrossTenantRepo = "repo-b"

// codeownersCrossTenantGraph returns repo-b's DECLARES_CODEOWNER row from Run
// and repo-b's CODEOWNERS last-match owner from RunSingle, regardless of which
// repository_id the caller requested -- the handler itself, not the graph
// double, is what must refuse to surface these rows for an ungranted caller.
func codeownersCrossTenantGraph() *recordingCodeownersGraphReader {
	return &recordingCodeownersGraphReader{
		runRows: []map[string]any{
			{"pattern": "*.go", "source_path": "CODEOWNERS", "order_index": int64(0), "owner_ref": "@example/team-b"},
		},
		singleRow: map[string]any{"owner_ref": "@example/team-b"},
	}
}

// codeownersCrossTenantCorrelations returns a manifest owner for repo-b with a
// resolved "exact" outcome, so a leak would surface through effective_owner's
// service-catalog precedence branch too, not only through ownership[].
func codeownersCrossTenantCorrelations() *fakeCodeownersCorrelationStore {
	return &fakeCodeownersCorrelationStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{RepositoryID: codeownersCrossTenantRepo, OwnerRef: "@example/team-b-manifest", Outcome: "exact"},
		},
	}
}

// codeownersScopedTestAuthContext builds a scoped auth.AuthContext
// granted allowedRepositoryIDs. It is this package's own double for root's
// scopedTestAuthContext (which this package cannot import without an import
// cycle): same mode and grant fields, nothing more.
func codeownersScopedTestAuthContext(tenant string, allowedRepositoryIDs []string) auth.AuthContext {
	return auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             tenant,
		WorkspaceID:          tenant,
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:" + tenant,
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: allowedRepositoryIDs,
	}
}

// TestCodeownersOwnershipScopedCallerCannotReadUngrantedRepository is the
// #5419 Phase 4b cross-tenant leak proof: a scoped caller granted only repo-a
// must never see repo-b's CODEOWNERS ownership rows or effective_owner when it
// requests ?repository_id=repo-b, even though the graph and correlation store
// both hold real repo-b data. Before the fix, ListOwnership ran the
// DECLARES_CODEOWNER read and resolveEffectiveRepositoryOwner unconditionally
// for whatever repository_id the caller supplied, so this case failed
// (leaked repo-b's row and manifest owner) until
// querycontract.RepositoryAccessFilterFromContext gated both read paths in
// ListOwnership.
func TestCodeownersOwnershipScopedCallerCannotReadUngrantedRepository(t *testing.T) {
	t.Parallel()

	newReq := func(authCtx *auth.AuthContext) (*httptest.ResponseRecorder, string) {
		mux := newCodeownersOwnershipMux(codeownersCrossTenantGraph(), codeownersCrossTenantCorrelations())
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id="+codeownersCrossTenantRepo, nil)
		if authCtx != nil {
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *authCtx))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w, w.Body.String()
	}

	decode := func(t *testing.T, body string) (ownership []OwnershipRow, effectiveOwner EffectiveRepositoryOwner) {
		t.Helper()
		var resp struct {
			Ownership      []OwnershipRow           `json:"ownership"`
			EffectiveOwner EffectiveRepositoryOwner `json:"effective_owner"`
		}
		if err := json.Unmarshal([]byte(body), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v; body = %s", err, body)
		}
		return resp.Ownership, resp.EffectiveOwner
	}

	t.Run("scoped caller granted only repo-a sees no repo-b data", func(t *testing.T) {
		t.Parallel()

		scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
		w, body := newReq(&scoped)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, body)
		}
		ownership, effectiveOwner := decode(t, body)
		if len(ownership) != 0 {
			t.Fatalf("scoped caller granted only repo-a leaked repo-b ownership rows: %+v", ownership)
		}
		if want := (EffectiveRepositoryOwner{}); effectiveOwner != want {
			t.Fatalf("scoped caller granted only repo-a leaked repo-b effective_owner: %+v, want zero value %+v", effectiveOwner, want)
		}
	})

	t.Run("scoped caller granted repo-b sees repo-b data", func(t *testing.T) {
		t.Parallel()

		scoped := codeownersScopedTestAuthContext("tenant-b", []string{codeownersCrossTenantRepo})
		w, body := newReq(&scoped)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, body)
		}
		ownership, effectiveOwner := decode(t, body)
		if len(ownership) != 1 {
			t.Fatalf("scoped caller granted repo-b did not see repo-b ownership rows: %+v", ownership)
		}
		if want := (EffectiveRepositoryOwner{OwnerRef: "@example/team-b-manifest", Source: EffectiveOwnerSourceServiceCatalog}); effectiveOwner != want {
			t.Fatalf("scoped caller granted repo-b: effective_owner = %+v, want %+v", effectiveOwner, want)
		}
	})

	t.Run("unscoped caller sees repo-b data", func(t *testing.T) {
		t.Parallel()

		w, body := newReq(nil)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, body)
		}
		ownership, effectiveOwner := decode(t, body)
		if len(ownership) != 1 {
			t.Fatalf("unscoped caller did not see repo-b ownership rows: %+v", ownership)
		}
		if want := (EffectiveRepositoryOwner{OwnerRef: "@example/team-b-manifest", Source: EffectiveOwnerSourceServiceCatalog}); effectiveOwner != want {
			t.Fatalf("unscoped caller: effective_owner = %+v, want %+v", effectiveOwner, want)
		}
	})
}

func TestCodeownersOwnershipScopedCallerNameAndSlugSelectorsFailClosed(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repo-a", Name: "service-a", RepoSlug: "acme/service-a"},
		{ID: "repo-b", Name: "service-b", RepoSlug: "acme/service-b"},
	}

	newHandler := func(graph *recordingCodeownersGraphReader) *http.ServeMux {
		handler := &Handler{
			Neo4j:        graph,
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: codeownersCrossTenantCorrelations(),
		}
		mux := http.NewServeMux()
		handler.Mount(mux)
		return mux
	}

	t.Run("scoped caller granted repo-a gets empty page for ungranted slug and name without leaking existence", func(t *testing.T) {
		t.Parallel()

		for _, rawSel := range []string{"acme/service-b", "service-b", "acme/does-not-exist"} {
			graph := &recordingCodeownersGraphReader{
				// Even if graph returns rows on ownership reads, selector resolution
				// with access filter must block before any ownership read runs.
				runRows: []map[string]any{},
			}
			mux := newHandler(graph)
			req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id="+rawSel, nil)
			scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("selector %q: status = %d, want %d; body = %s", rawSel, got, want, w.Body.String())
			}
			var resp struct {
				Ownership      []OwnershipRow           `json:"ownership"`
				EffectiveOwner EffectiveRepositoryOwner `json:"effective_owner"`
				DefaultOwners  []string                 `json:"default_owners"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if len(resp.Ownership) != 0 || resp.EffectiveOwner != (EffectiveRepositoryOwner{}) || len(resp.DefaultOwners) != 0 {
				t.Fatalf("selector %q leaked data: %+v", rawSel, resp)
			}
		}
	})

	t.Run("scoped caller granted repo-a resolves granted slug to canonical repo-a", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCodeownersGraphReader{
			runRows: []map[string]any{
				{"pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-a"},
			},
			singleRow: map[string]any{
				"owner_refs": []any{"@acme/team-a"},
			},
		}
		handler := &Handler{
			Neo4j:        graph,
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id=acme/service-a", nil)
		scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		var resp struct {
			RepositoryID   string                   `json:"repository_id"`
			Ownership      []OwnershipRow           `json:"ownership"`
			EffectiveOwner EffectiveRepositoryOwner `json:"effective_owner"`
			DefaultOwners  []string                 `json:"default_owners"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.RepositoryID, "repo-a"; got != want {
			t.Fatalf("repository_id = %q, want %q", got, want)
		}
		if len(resp.Ownership) != 1 || resp.EffectiveOwner.OwnerRef != "@acme/team-a" {
			t.Fatalf("unexpected response: %+v", resp)
		}
	})

	t.Run("scoped caller bulk repository_ids filters out ungranted repositories", func(t *testing.T) {
		t.Parallel()

		// Simulate a graph that obeys the selector query's scoped grant filter
		// (returning no rows for ungranted acme/service-b) while still holding
		// DECLARES_CODEOWNER rows for both tenants so the handler's own grant
		// filter is also proven.
		graph := &recordingCodeownersGraphReader{
			runRowsByCall: [][]map[string]any{
				// Call 1: selector fallback graph lookup for ungranted acme/service-b -> 0 rows under tenant-a grant.
				{},
				// Call 2: bulk edges hydration for resolved granted repo-a.
				{
					{"repository_id": "repo-a", "repository_name": "service-a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-a"},
					{"repository_id": "repo-b", "repository_name": "service-b", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-b"},
				},
			},
		}
		mux := newHandler(graph)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids=acme/service-a,acme/service-b,repo-b", nil)
		scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if len(graph.runParams) < 2 {
			t.Fatalf("expected selector + hydration graph calls, got %d", len(graph.runParams))
		}
		if !querycontract.GraphParamContains(graph.runParams[0], "allowed_repository_ids", "repo-a") {
			t.Fatalf("selector graph lookup missing allowed_repository_ids grant: %#v", graph.runParams[0])
		}
		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 1; got != want {
			t.Fatalf("count = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if resp.Repositories[0].RepositoryID != "repo-a" {
			t.Fatalf("leaked ungranted repository: %+v", resp.Repositories)
		}
	})

	t.Run("grantless scoped caller in bulk mode returns empty without reading graph", func(t *testing.T) {
		t.Parallel()

		graph := codeownersCrossTenantGraph()
		mux := newHandler(graph)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=10", nil)
		scoped := codeownersScopedTestAuthContext("tenant-empty", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if len(graph.runCyphers) != 0 {
			t.Fatalf("grantless scoped caller touched graph: %d calls", len(graph.runCyphers))
		}
	})

	t.Run("scoped caller bulk owner_ref mode binds grant predicate and strips cross-tenant rows", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCodeownersGraphReader{
			runRowsByCall: [][]map[string]any{
				// Even if a misbehaving graph double returns both repo-a and repo-b,
				// Cypher must bind allowed_repository_ids AND decodeBulkRepoPage must
				// strip repo-b before edge hydration.
				{
					{"repository_id": "repo-a", "repository_name": "service-a", "edge_count": int64(1)},
					{"repository_id": "repo-b", "repository_name": "service-b", "edge_count": int64(1)},
				},
				{
					{"repository_id": "repo-a", "repository_name": "service-a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team"},
				},
			},
		}
		mux := newHandler(graph)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?owner_ref=@acme/team&limit=10", nil)
		scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if len(graph.runCyphers) != 2 {
			t.Fatalf("graph Run calls = %d, want 2", len(graph.runCyphers))
		}
		if !strings.Contains(graph.runCyphers[0], "repo.id IN $allowed_repository_ids") {
			t.Fatalf("owner_ref query missing scoped grant predicate: %q", graph.runCyphers[0])
		}
		if !querycontract.GraphParamContains(graph.runParams[0], "allowed_repository_ids", "repo-a") {
			t.Fatalf("owner_ref query missing allowed_repository_ids: %#v", graph.runParams[0])
		}
		if !querycontract.GraphParamContains(graph.runParams[1], "repo_ids", "repo-a") ||
			querycontract.GraphParamContains(graph.runParams[1], "repo_ids", "repo-b") {
			t.Fatalf("edge hydration leaked ungranted repo_ids: %#v", graph.runParams[1])
		}
		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 1; got != want || resp.Repositories[0].RepositoryID != "repo-a" {
			t.Fatalf("owner_ref response leaked cross-tenant data: %+v", resp)
		}
	})

	t.Run("scoped caller unfiltered bulk mode binds grant predicate and strips cross-tenant rows", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCodeownersGraphReader{
			runRowsByCall: [][]map[string]any{
				{
					{"repository_id": "repo-a", "repository_name": "service-a", "edge_count": int64(1)},
					{"repository_id": "repo-b", "repository_name": "service-b", "edge_count": int64(1)},
				},
				{
					{"repository_id": "repo-a", "repository_name": "service-a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team"},
				},
			},
		}
		mux := newHandler(graph)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=10", nil)
		scoped := codeownersScopedTestAuthContext("tenant-a", []string{"repo-a"})
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if len(graph.runCyphers) != 2 {
			t.Fatalf("graph Run calls = %d, want 2", len(graph.runCyphers))
		}
		if !strings.Contains(graph.runCyphers[0], "repo.id IN $allowed_repository_ids") {
			t.Fatalf("unfiltered bulk query missing scoped grant predicate: %q", graph.runCyphers[0])
		}
		if !querycontract.GraphParamContains(graph.runParams[0], "allowed_repository_ids", "repo-a") {
			t.Fatalf("unfiltered bulk query missing allowed_repository_ids: %#v", graph.runParams[0])
		}
		if !querycontract.GraphParamContains(graph.runParams[1], "repo_ids", "repo-a") ||
			querycontract.GraphParamContains(graph.runParams[1], "repo_ids", "repo-b") {
			t.Fatalf("edge hydration leaked ungranted repo_ids: %#v", graph.runParams[1])
		}
		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 1; got != want || resp.Repositories[0].RepositoryID != "repo-a" {
			t.Fatalf("unfiltered bulk response leaked cross-tenant data: %+v", resp)
		}
	})
}
