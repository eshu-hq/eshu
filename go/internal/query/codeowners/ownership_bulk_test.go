// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type stubCodeownersContentStore struct {
	content.FakePortContentStore
	entries []querycontract.RepositoryCatalogEntry
}

func (s stubCodeownersContentStore) MatchRepositories(_ context.Context, _ string) ([]querycontract.RepositoryCatalogEntry, error) {
	return s.entries, nil
}

func (s stubCodeownersContentStore) ListRepositories(_ context.Context) ([]querycontract.RepositoryCatalogEntry, error) {
	return s.entries, nil
}

func TestCodeownersOwnershipResolvesNameAndSlugSelectors(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments"},
		{ID: "repository:r_billing", Name: "billing", RepoSlug: "acme/billing"},
		{ID: "repository:r_dup1", Name: "shared", RepoSlug: "org1/shared"},
		{ID: "repository:r_dup2", Name: "shared", RepoSlug: "org2/shared"},
	}

	for _, tc := range []struct {
		name     string
		selector string
		wantRepo string
	}{
		{name: "canonical id", selector: "repository:r_payments", wantRepo: "repository:r_payments"},
		{name: "repository name", selector: "payments", wantRepo: "repository:r_payments"},
		{name: "org/repo slug", selector: "acme/payments", wantRepo: "repository:r_payments"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			graph := &recordingCodeownersGraphReader{
				runRows: []map[string]any{
					{"pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/payments"},
				},
				singleRow: map[string]any{
					"owner_refs": []any{"@acme/payments", "@acme/platform"},
				},
			}
			handler := &Handler{
				Neo4j:        graph,
				Content:      stubCodeownersContentStore{entries: entries},
				Correlations: &fakeCodeownersCorrelationStore{},
			}
			mux := http.NewServeMux()
			handler.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id="+tc.selector, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			if got, want := graph.lastRunParams["repo_id"], tc.wantRepo; got != want {
				t.Fatalf("graph repo_id = %#v, want %#v", got, want)
			}

			var resp struct {
				RepositoryID   string                   `json:"repository_id"`
				EffectiveOwner EffectiveRepositoryOwner `json:"effective_owner"`
				DefaultOwners  []string                 `json:"default_owners"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if got, want := resp.RepositoryID, tc.wantRepo; got != want {
				t.Fatalf("repository_id = %q, want %q", got, want)
			}
			if want := (EffectiveRepositoryOwner{OwnerRef: "@acme/payments", Source: EffectiveOwnerSourceCodeowners}); resp.EffectiveOwner != want {
				t.Fatalf("effective_owner = %+v, want %+v", resp.EffectiveOwner, want)
			}
			if want := []string{"@acme/payments", "@acme/platform"}; !reflect.DeepEqual(resp.DefaultOwners, want) {
				t.Fatalf("default_owners = %#v, want %#v", resp.DefaultOwners, want)
			}
		})
	}

	t.Run("ambiguous name returns 409", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{
			Neo4j:        &recordingCodeownersGraphReader{},
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id=shared", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusConflict; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})

	t.Run("unknown non-canonical selector returns 404 for unscoped caller", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{
			Neo4j:        &recordingCodeownersGraphReader{},
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id=acme/does-not-exist", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusNotFound; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})
}

func TestCodeownersOwnershipBulkFleetListingPaginatesDeterministically(t *testing.T) {
	t.Parallel()

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "edge_count": int64(2)},
				{"repository_id": "repository:r_beta", "repository_name": "beta", "edge_count": int64(1)},
			},
			{
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/b"},
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/a"},
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "/docs/", "source_path": ".github/CODEOWNERS", "order_index": int64(1), "owner_ref": "@org/docs"},
			},
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}

	var resp struct {
		Repositories []RepositoryOwnershipSummary `json:"repositories"`
		Count        int                          `json:"count"`
		Limit        int                          `json:"limit"`
		Truncated    bool                         `json:"truncated"`
		NextCursor   struct {
			AfterRepositoryID string `json:"after_repository_id"`
		} `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v; body = %s", err, w.Body.String())
	}
	if got, want := resp.Count, 1; got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if !resp.Truncated {
		t.Fatal("truncated = false, want true")
	}
	if got, want := resp.NextCursor.AfterRepositoryID, "repository:r_alpha"; got != want {
		t.Fatalf("next_cursor.after_repository_id = %q, want %q", got, want)
	}
	if len(resp.Repositories) != 1 {
		t.Fatalf("len(repositories) = %d, want 1", len(resp.Repositories))
	}
	got := resp.Repositories[0]
	if got.RepositoryID != "repository:r_alpha" || got.RepositoryName != "alpha" || !got.HasCodeowners {
		t.Fatalf("repositories[0] = %+v, want alpha with HasCodeowners=true", got)
	}
	if want := []string{"@org/a", "@org/b"}; !reflect.DeepEqual(got.DefaultOwners, want) {
		t.Fatalf("default_owners = %#v, want %#v", got.DefaultOwners, want)
	}
	if got, want := len(got.PathOverrideOwners), 1; got != want {
		t.Fatalf("len(path_override_owners) = %d, want %d", got, want)
	}
}

func TestCodeownersOwnershipBulkByOwnerRefAnchorsOnCodeownerTeamIndex(t *testing.T) {
	t.Parallel()

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_api", "repository_name": "api", "edge_count": int64(1)},
			},
			{
				{"repository_id": "repository:r_api", "repository_name": "api", "pattern": "*", "source_path": "CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/platform"},
			},
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?owner_ref=@org/platform&after_repository_id=repository:r_a&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if len(graph.runCyphers) != 2 {
		t.Fatalf("graph Run calls = %d, want 2", len(graph.runCyphers))
	}
	if !strings.Contains(graph.runCyphers[0], "MATCH (team:CodeownerTeam {ref: $owner_ref})<-[rel:DECLARES_CODEOWNER]-(repo:Repository)") {
		t.Fatalf("first query did not anchor on CodeownerTeam.ref index: %q", graph.runCyphers[0])
	}
	if !strings.Contains(graph.runCyphers[0], "repo.id > $after_repository_id") {
		t.Fatalf("first query missing keyset cursor predicate: %q", graph.runCyphers[0])
	}
	if got, want := graph.runParams[0]["owner_ref"], "@org/platform"; got != want {
		t.Fatalf("params[owner_ref] = %#v, want %#v", got, want)
	}
}

func TestCodeownersOwnershipBulkByRepositoryIDsResolvesSelectorsAndBoundsCount(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_a", Name: "svc-a", RepoSlug: "acme/svc-a"},
		{ID: "repository:r_b", Name: "svc-b", RepoSlug: "acme/svc-b"},
	}

	t.Run("comma-separated and repeated repository_ids include repos without CODEOWNERS", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCodeownersGraphReader{
			runRows: []map[string]any{
				{"repository_id": "repository:r_a", "repository_name": "svc-a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-a"},
			},
		}
		handler := &Handler{
			Neo4j:        graph,
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids=acme/svc-a,repository:r_a&repository_ids=svc-b", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}

		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 2; got != want {
			t.Fatalf("count = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if resp.Repositories[0].RepositoryID != "repository:r_a" || !resp.Repositories[0].HasCodeowners {
			t.Fatalf("repositories[0] = %+v, want r_a with HasCodeowners=true", resp.Repositories[0])
		}
		if resp.Repositories[1].RepositoryID != "repository:r_b" || resp.Repositories[1].HasCodeowners {
			t.Fatalf("repositories[1] = %+v, want r_b with HasCodeowners=false", resp.Repositories[1])
		}
	})

	t.Run("rejects more than 100 repository_ids", func(t *testing.T) {
		t.Parallel()
		ids := make([]string, 0, 101)
		for i := range 101 {
			ids = append(ids, fmt.Sprintf("repo-%d", i))
		}
		mux := newCodeownersOwnershipMux(&recordingCodeownersGraphReader{}, &fakeCodeownersCorrelationStore{})
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids="+strings.Join(ids, ","), nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusBadRequest; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})

	t.Run("rejects conflicting single-repo and bulk params", func(t *testing.T) {
		t.Parallel()
		mux := newCodeownersOwnershipMux(&recordingCodeownersGraphReader{}, &fakeCodeownersCorrelationStore{})
		for _, target := range []string{
			"/api/v0/codeowners/ownership?repository_id=repo-1&repository_ids=repo-2",
			"/api/v0/codeowners/ownership?repository_id=repo-1&owner_ref=@org/team",
			"/api/v0/codeowners/ownership?repository_id=repo-1&after_repository_id=repo-0",
			"/api/v0/codeowners/ownership?after_order_index=0&after_pattern=*&after_ref=@org/team",
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("%s: status = %d, want %d; body = %s", target, got, want, w.Body.String())
			}
		}
	})

	t.Run("rejects empty repository_ids sentinel from MCP fail-closed", func(t *testing.T) {
		t.Parallel()
		graph := &recordingCodeownersGraphReader{}
		mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})
		for _, target := range []string{
			"/api/v0/codeowners/ownership?repository_ids=,",
			"/api/v0/codeowners/ownership?repository_id=repo-1&repository_ids=,",
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("%s: status = %d, want %d; body = %s", target, got, want, w.Body.String())
			}
		}
		if len(graph.runCyphers) != 0 {
			t.Fatalf("empty repository_ids sentinel touched graph: %d calls", len(graph.runCyphers))
		}
	})
}

func TestCodeownersOwnershipBulkSingleRepoOver200EdgesNotTruncated(t *testing.T) {
	t.Parallel()

	edgeRows := make([]map[string]any, 0, 250)
	edgeRows = append(edgeRows, map[string]any{
		"repository_id":   "repository:r_large",
		"repository_name": "large",
		"pattern":         "*",
		"source_path":     ".github/CODEOWNERS",
		"order_index":     int64(0),
		"owner_ref":       "@org/default",
	})
	for i := 1; i < 250; i++ {
		edgeRows = append(edgeRows, map[string]any{
			"repository_id":   "repository:r_large",
			"repository_name": "large",
			"pattern":         fmt.Sprintf("/pkg/p%03d/", i),
			"source_path":     ".github/CODEOWNERS",
			"order_index":     int64(i),
			"owner_ref":       fmt.Sprintf("@org/team-%03d", i),
		})
	}

	graph := &recordingCodeownersGraphReader{
		runRows: edgeRows,
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids=repository:r_large&limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := graph.lastRunParams["limit"], codeownersBulkMaxEdgeLimit+1; got != want {
		t.Fatalf("edge query limit = %#v, want %#v (never shrink below codeownersBulkMaxEdgeLimit+1)", got, want)
	}

	var resp struct {
		Repositories []RepositoryOwnershipSummary `json:"repositories"`
		Truncated    bool                         `json:"truncated"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if resp.Truncated {
		t.Fatal("truncated = true, want false for 250-edge single repo")
	}
	if len(resp.Repositories) != 1 || resp.Repositories[0].RuleCount != 250 {
		t.Fatalf("repositories = %+v, want 1 repo with rule_count=250", resp.Repositories)
	}
	if want := []string{"@org/default"}; !reflect.DeepEqual(resp.Repositories[0].DefaultOwners, want) {
		t.Fatalf("default_owners = %#v, want %#v", resp.Repositories[0].DefaultOwners, want)
	}
}

func TestCodeownersOwnershipBulkEdgeOverflowTrimsToCompleteRepos(t *testing.T) {
	t.Parallel()

	// Build codeownersBulkMaxEdgeLimit+1 (10001) edge rows: 5000 for r_a, 5001 for r_b.
	// r_c is on the requested page too, with its edges pushed past the cap.
	// Only r_a is complete; r_b is partial and r_c must NOT be emitted with has_codeowners=false.
	edgeRows := make([]map[string]any, 0, codeownersBulkMaxEdgeLimit+1)
	edgeRows = append(edgeRows, map[string]any{
		"repository_id":   "repository:r_a",
		"repository_name": "alpha",
		"pattern":         "*",
		"source_path":     ".github/CODEOWNERS",
		"order_index":     int64(0),
		"owner_ref":       "@org/alpha",
	})
	for i := 1; i < 5000; i++ {
		edgeRows = append(edgeRows, map[string]any{
			"repository_id":   "repository:r_a",
			"repository_name": "alpha",
			"pattern":         fmt.Sprintf("/a/%04d/", i),
			"source_path":     ".github/CODEOWNERS",
			"order_index":     int64(i),
			"owner_ref":       "@org/alpha-sub",
		})
	}
	for i := 0; i < codeownersBulkMaxEdgeLimit+1-5000; i++ {
		edgeRows = append(edgeRows, map[string]any{
			"repository_id":   "repository:r_b",
			"repository_name": "beta",
			"pattern":         fmt.Sprintf("/b/%04d/", i),
			"source_path":     ".github/CODEOWNERS",
			"order_index":     int64(i),
			"owner_ref":       "@org/beta-sub",
		})
	}

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_a", "repository_name": "alpha", "edge_count": int64(5000)},
				{"repository_id": "repository:r_b", "repository_name": "beta", "edge_count": int64(6000)},
				{"repository_id": "repository:r_c", "repository_name": "gamma", "edge_count": int64(10)},
			},
			edgeRows,
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}

	var resp struct {
		Repositories []RepositoryOwnershipSummary `json:"repositories"`
		Count        int                          `json:"count"`
		Truncated    bool                         `json:"truncated"`
		NextCursor   struct {
			AfterRepositoryID string `json:"after_repository_id"`
		} `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !resp.Truncated {
		t.Fatal("truncated = false, want true when edge cap overflows")
	}
	if got, want := resp.Count, 1; got != want {
		t.Fatalf("count = %d, want %d (only complete repo r_a; never emit partial r_b or false-empty r_c)", got, want)
	}
	if got, want := resp.Repositories[0].RepositoryID, "repository:r_a"; got != want {
		t.Fatalf("repositories[0].repository_id = %q, want %q", got, want)
	}
	if got, want := resp.Repositories[0].RuleCount, 5000; got != want {
		t.Fatalf("repositories[0].rule_count = %d, want %d", got, want)
	}
	if got, want := resp.NextCursor.AfterRepositoryID, "repository:r_a"; got != want {
		t.Fatalf("next_cursor.after_repository_id = %q, want %q", got, want)
	}
}

func TestCodeownersOwnershipBulkFirstRepoEdgeOverflowResolvesExactDefaultOwners(t *testing.T) {
	t.Parallel()

	// Very first repo r_huge alone exceeds codeownersBulkMaxEdgeLimit (10001 rows).
	// The first 10000 edges contain only path overrides, while the catch-all rule
	// sits past the edge cap and is returned accurately by LastMatchOwnerCypher.
	edgeRows := make([]map[string]any, 0, codeownersBulkMaxEdgeLimit+1)
	for i := 0; i < codeownersBulkMaxEdgeLimit+1; i++ {
		edgeRows = append(edgeRows, map[string]any{
			"repository_id":   "repository:r_huge",
			"repository_name": "huge",
			"pattern":         fmt.Sprintf("/dir/%05d/", i),
			"source_path":     ".github/CODEOWNERS",
			"order_index":     int64(i),
			"owner_ref":       "@org/path-team",
		})
	}

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_huge", "repository_name": "huge", "edge_count": int64(12000)},
				{"repository_id": "repository:r_next", "repository_name": "next", "edge_count": int64(2)},
			},
			edgeRows,
		},
		singleRow: map[string]any{
			"is_catch_all": int64(1),
			"order_index":  int64(11999),
			"pattern":      "*",
			"owner_refs":   []any{"@org/catchall-b", "@org/catchall-a"},
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}

	var resp struct {
		Repositories []RepositoryOwnershipSummary `json:"repositories"`
		Count        int                          `json:"count"`
		Truncated    bool                         `json:"truncated"`
		NextCursor   struct {
			AfterRepositoryID string `json:"after_repository_id"`
		} `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !resp.Truncated {
		t.Fatal("truncated = false, want true when first repo overflows edge cap")
	}
	if got, want := resp.Count, 1; got != want {
		t.Fatalf("count = %d, want %d (must not emit r_next with false has_codeowners=false)", got, want)
	}
	if got, want := resp.Repositories[0].RepositoryID, "repository:r_huge"; got != want {
		t.Fatalf("repositories[0].repository_id = %q, want %q", got, want)
	}
	if want := []string{"@org/catchall-a", "@org/catchall-b"}; !reflect.DeepEqual(resp.Repositories[0].DefaultOwners, want) {
		t.Fatalf("default_owners = %#v, want %#v (resolved via LastMatchOwnerCypher)", resp.Repositories[0].DefaultOwners, want)
	}
	if got, want := graph.lastSingleArgs["repo_id"], "repository:r_huge"; got != want {
		t.Fatalf("LastMatchOwnerCypher repo_id = %#v, want %#v", got, want)
	}
	if got, want := resp.NextCursor.AfterRepositoryID, "repository:r_huge"; got != want {
		t.Fatalf("next_cursor.after_repository_id = %q, want %q", got, want)
	}
}

func TestCodeownersOwnershipBulkRepositoryIDsBatchesGraphSelectorLookup(t *testing.T) {
	t.Parallel()

	t.Run("multi-slug request uses at most 1 batched graph selector lookup and enforces scoped grants", func(t *testing.T) {
		t.Parallel()
		graph := &recordingCodeownersGraphReader{
			runRowsByCall: [][]map[string]any{
				// Call 0: single batched selector lookup returning granted + cross-tenant row
				// (handler must bind allowed_repository_ids AND drop cross-tenant rows).
				{
					{"id": "repository:r_1", "name": "svc-1", "repo_slug": "acme/svc-1"},
					{"id": "repository:r_2", "name": "svc-2", "repo_slug": "acme/svc-2"},
					{"id": "repository:r_secret", "name": "secret", "repo_slug": "other/secret"},
				},
				// Call 1: bulk edge hydration for resolved granted repos.
				{
					{"repository_id": "repository:r_1", "repository_name": "svc-1", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-1"},
					{"repository_id": "repository:r_3", "repository_name": "svc-3", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-3"},
				},
			},
		}
		handler := &Handler{
			Neo4j:        graph,
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		// 4 non-canonical selectors + 2 canonical IDs (1 granted, 1 ungranted).
		req := httptest.NewRequest(
			http.MethodGet,
			"/api/v0/codeowners/ownership?repository_ids=acme/svc-1,svc-2,other/secret,unknown/repo,repository:r_3,repository:r_ungranted",
			nil,
		)
		scoped := codeownersScopedTestAuthContext("tenant-acme", []string{"repository:r_1", "repository:r_2", "repository:r_3"})
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), scoped))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		// Exactly 2 graph calls total: 1 batched selector lookup + 1 bulk edge hydration.
		if got, want := len(graph.runCyphers), 2; got != want {
			t.Fatalf("graph Run call count = %d, want %d (1 batched selector + 1 edge hydration)", got, want)
		}
		if !querycontract.GraphParamContains(graph.runParams[0], "allowed_repository_ids", "repository:r_1") {
			t.Fatalf("batched selector lookup missing allowed_repository_ids: %#v", graph.runParams[0])
		}
		if !strings.Contains(graph.runCyphers[0], "$selectors") {
			t.Fatalf("batched selector lookup missing $selectors param: %q", graph.runCyphers[0])
		}

		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 3; got != want {
			t.Fatalf("count = %d, want %d; body = %s", got, want, w.Body.String())
		}
		gotIDs := []string{resp.Repositories[0].RepositoryID, resp.Repositories[1].RepositoryID, resp.Repositories[2].RepositoryID}
		wantIDs := []string{"repository:r_1", "repository:r_2", "repository:r_3"}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("resolved repo IDs = %#v, want %#v", gotIDs, wantIDs)
		}
	})

	t.Run("batched graph selector lookup detects ambiguity and returns 409", func(t *testing.T) {
		t.Parallel()
		graph := &recordingCodeownersGraphReader{
			runRowsByCall: [][]map[string]any{
				{
					{"id": "repository:r_dup1", "name": "shared", "repo_slug": "org1/shared"},
					{"id": "repository:r_dup2", "name": "shared", "repo_slug": "org2/shared"},
				},
			},
		}
		mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids=shared", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusConflict; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if got, want := len(graph.runCyphers), 1; got != want {
			t.Fatalf("graph Run call count = %d, want %d", got, want)
		}
	})
}
